package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/halaostory/halaos/internal/ai"
	"github.com/halaostory/halaos/internal/ai/agent"
	"github.com/halaostory/halaos/internal/ai/provider"
	"github.com/halaostory/halaos/internal/alerts"
	"github.com/halaostory/halaos/internal/billing"
	"github.com/halaostory/halaos/internal/config"
	"github.com/halaostory/halaos/internal/devices"
	"github.com/halaostory/halaos/internal/edition"
	"github.com/halaostory/halaos/internal/email"
	"github.com/halaostory/halaos/internal/govfiling"
	"github.com/halaostory/halaos/internal/holiday"
	"github.com/halaostory/halaos/internal/integration"
	"github.com/halaostory/halaos/internal/leavepolicy"
	"github.com/halaostory/halaos/internal/lifecycle"
	"github.com/halaostory/halaos/internal/payroll"
	"github.com/halaostory/halaos/internal/routines"
	"github.com/halaostory/halaos/internal/sggov"
	"github.com/halaostory/halaos/internal/store"
	"github.com/halaostory/halaos/internal/workflow"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg := config.Load()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool, err := pgxpool.New(ctx, cfg.Postgres.DSN())
	if err != nil {
		logger.Error("failed to create db pool", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr,
		Password: cfg.Redis.Password,
	})
	defer rdb.Close()

	queries := store.New(pool)
	calculator := payroll.NewCalculator(queries, pool, logger)
	provisioningSvc := integration.NewProvisioningService(queries, logger)
	workflowEngine := workflow.NewEngine(queries, pool, logger)

	// AI provider (optional — for executive briefings + workflow agent)
	var aiProvider provider.Provider
	if cfg.AI.Enabled {
		switch {
		case cfg.AI.AnthropicKey != "":
			aiProvider = provider.NewAnthropic(cfg.AI.AnthropicKey, "")
			logger.Info("worker AI provider: Anthropic")
		case cfg.AI.OpenAIKey != "":
			aiProvider = provider.NewOpenAI(cfg.AI.OpenAIKey, "")
			logger.Info("worker AI provider: OpenAI")
		}
	}

	// Email service (for drip campaigns)
	emailSvc := email.NewService(cfg.Resend.APIKey, cfg.Resend.From, cfg.Resend.BaseURL, logger)
	if emailSvc.IsEnabled() {
		logger.Info("worker email service enabled")
	}

	// Build workflow trigger dispatcher with optional AI evaluator
	var triggerDispatcher *workflow.TriggerDispatcher
	{
		var agentEvaluator *workflow.AgentEvaluator
		if aiProvider != nil {
			// Build executor for workflow agent (reuses processAgentTasks pattern)
			billingSvc := billing.NewService(queries, logger)
			toolRegistry := ai.NewToolRegistry(queries, pool)
			agentRegistry := agent.NewRegistry(queries, logger)
			executor := agent.NewExecutor(aiProvider, toolRegistry, billingSvc, agentRegistry, queries, logger, nil, nil)
			agentEvaluator = workflow.NewAgentEvaluator(executor, queries, pool, logger)
			logger.Info("workflow agent evaluator enabled")
		}
		triggerDispatcher = workflow.NewTriggerDispatcher(queries, agentEvaluator, workflowEngine, pool, logger)
	}

	logger.Info("worker started")

	// Event outbox processor + agent task executor
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				processEvents(ctx, queries, calculator, provisioningSvc, triggerDispatcher, pool, logger)
				processAgentTasks(ctx, cfg, queries, pool, logger)
			}
		}
	}()

	// Government filing agent: runs approved submissions (API / e-mail / browser).
	govSvc := govfiling.NewService(queries, pool, logger,
		govfiling.ServiceConfigFromEnv(cfg.Integration.EncryptionKey, aiProvider, email.NewSender(cfg.SMTP, logger), logger))
	deviceSvc := devices.NewServiceFromKey(queries, logger, cfg.Integration.EncryptionKey)
	routineEngine := &routines.Engine{Service: routines.NewService(queries, logger), Gov: govSvc, Calculator: calculator, Enabled: ed.Enabled}
	govSvc.SetPolicy(routineEngine.Policy)
	alertSvc := alerts.NewServiceFromKey(queries, cfg.Integration.EncryptionKey, logger, cfg.Resend.BaseURL)
	routineEngine.SetNotifier(alertSvc)
	govSvc.SetNotifier(alertSvc) // pings the team chat when a run needs a person (QR scan, OTP, confirm)
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		var lastAutopilot time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if time.Since(lastAutopilot) >= time.Hour {
					lastAutopilot = time.Now()
					r := govSvc.Autopilot(ctx)
					logger.Info("gov filing autopilot", "prepared", r.Prepared, "failed", r.Failed, "state_registrations", r.Registrations, "new_hire_forms", r.NewHireForms)
					routineEngine.RecordAutopilot(ctx, r)
					if n := alertSvc.FilingDigest(ctx); n > 0 {
						logger.Info("slack filing digests sent", "companies", n)
					}
				}
				if n := routineEngine.CheckPayrollRuns(ctx); n > 0 {
					logger.Info("pre-payroll check", "runs", n)
				}
				if n := govSvc.ProcessQueue(ctx); n > 0 {
					logger.Info("gov filing runs started", "count", n)
				}
				if n := deviceSvc.ProcessQueue(ctx); n > 0 {
					logger.Info("device actions processed", "count", n)
				}
			}
		}
	}()

	// Periodic jobs
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runPeriodicJobs(ctx, queries, pool, rdb, aiProvider, workflowEngine, calculator, emailSvc, logger)
			}
		}
	}()

	// Wait for shutdown signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	logger.Info("received signal, shutting down", "signal", sig.String())
	cancel()
	time.Sleep(2 * time.Second)
	logger.Info("worker stopped")
}

func processEvents(ctx context.Context, queries *store.Queries, calculator *payroll.Calculator, provisioningSvc *integration.ProvisioningService, dispatcher *workflow.TriggerDispatcher, pool *pgxpool.Pool, logger *slog.Logger) {
	events, err := queries.GetPendingEvents(ctx, 50)
	if err != nil {
		logger.Error("failed to get pending events", "error", err)
		return
	}

	for _, ev := range events {
		if err := dispatchEvent(ctx, queries, calculator, provisioningSvc, dispatcher, pool, ev, logger); err != nil {
			logger.Error("event dispatch failed",
				"event_id", ev.ID,
				"event_type", ev.EventType,
				"error", err,
			)
			_ = queries.MarkEventFailed(ctx, store.MarkEventFailedParams{
				ID:           ev.ID,
				ErrorMessage: strPtr(err.Error()),
			})
			continue
		}
		_ = queries.MarkEventProcessed(ctx, ev.ID)
	}
}

func dispatchEvent(ctx context.Context, queries *store.Queries, calculator *payroll.Calculator, provisioningSvc *integration.ProvisioningService, dispatcher *workflow.TriggerDispatcher, pool *pgxpool.Pool, ev store.HrEvent, logger *slog.Logger) error {
	logger.Info("processing event", "type", ev.EventType, "aggregate", ev.AggregateType, "id", ev.AggregateID)

	switch ev.EventType {
	case "payroll.run_requested":
		return handlePayrollRunRequested(ctx, queries, calculator, pool, ev, logger)

	case "employee.hired", "employee.terminated", "employee.transferred":
		logger.Info("employee lifecycle event — scheduling provisioning", "type", ev.EventType, "employee_id", ev.AggregateID)
		if err := provisioningSvc.ScheduleFromEvent(ctx, ev); err != nil {
			logger.Error("provisioning schedule failed", "event_type", ev.EventType, "error", err)
		}
		return nil

	case "leave.requested":
		return dispatcher.DispatchForEvent(ctx, ev.CompanyID, "on_created", "leave_request", ev.AggregateID)

	case "overtime.requested":
		return dispatcher.DispatchForEvent(ctx, ev.CompanyID, "on_created", "overtime_request", ev.AggregateID)

	case "employee.self_onboarded":
		logger.Info("new hire completed self-onboarding", "employee_id", ev.AggregateID)
		return nil

	case "leave.approved", "leave.cancelled":
		logger.Info("leave event processed", "type", ev.EventType)
		return nil

	case "overtime.approved":
		logger.Info("overtime event processed", "type", ev.EventType)
		return nil

	default:
		logger.Warn("unhandled event type", "type", ev.EventType)
		return nil
	}
}

// ed is the product edition; jobs of modules the edition does not ship are skipped.
var ed = edition.Load()

func runPeriodicJobs(ctx context.Context, queries *store.Queries, pool *pgxpool.Pool, _ *redis.Client, aiProvider provider.Provider, workflowEngine *workflow.Engine, calculator *payroll.Calculator, emailSvc *email.Service, logger *slog.Logger) {
	logger.Info("running periodic jobs")

	// Auto-close open attendance records from previous day
	if ed.Enabled(edition.ModAttendance) {
		autoCloseAttendance(ctx, queries, logger)
	}

	// Apply scheduled separations whose last working day has arrived
	// (marks employee separated + enqueues access revocation).
	lifecycleSvc := lifecycle.NewService(queries, pool, logger)
	lifecycleSvc.SetAccountingEmitter(integration.NewAccountingEmitter(queries, logger))
	lifecycleSvc.SetDevices(devices.NewServiceFromKey(queries, logger, os.Getenv("INTEGRATION_ENCRYPTION_KEY")))
	lifecycleSvc.SetRoutines(&routines.Engine{Service: routines.NewService(queries, logger), Enabled: ed.Enabled})
	if n := lifecycleSvc.ProcessDueSeparations(ctx); n > 0 {
		logger.Info("applied scheduled separations", "count", n)
	}

	// Check for overdue leave accruals (monthly)
	accrueLeaveBalances(ctx, queries, logger)

	// Re-apply rule-based leave policies (tenure upgrades, department moves)
	if ed.Enabled(edition.ModTimeOff) {
		if n := leavepolicy.NewService(queries, logger).ApplyAll(ctx); n > 0 {
			logger.Info("leave policy entitlements updated", "changes", n)
		}
	}

	// Year-end leave carryover (runs in January)
	processLeaveCarryover(ctx, queries, logger)

	// Monthly free tier token grant (1st of each month)
	grantFreeTokens(ctx, queries, logger)

	// Scan for contract milestones (probation ending, contract expiring, anniversaries)
	scanContractMilestones(ctx, queries, logger)

	// Clean up old milestones
	_ = queries.DeleteOldMilestones(ctx)

	// Mark overdue tax filings
	_ = queries.MarkOverdueFilings(ctx)

	// Mark expired documents (201 file)
	_ = queries.MarkExpiredDocuments(ctx)

	// Detect no-show employees and send notifications (10 AM only)
	if ed.Enabled(edition.ModAttendance) {
		checkNoShows(ctx, queries, pool, logger)
	}

	// Follow up on unresolved absences (3 PM only)
	if ed.Enabled(edition.ModAttendance) {
		checkAbsenceFollowup(ctx, queries, pool, logger)
	}

	// Calculate flight risk scores (weekly, Monday only)
	if ed.Enabled(edition.ModIntelligence) {
		calculateFlightRisk(ctx, queries, pool, logger)
	}

	// Calculate team health scores (weekly, Monday only)
	if ed.Enabled(edition.ModIntelligence) {
		calculateTeamHealth(ctx, queries, pool, logger)
	}

	// Calculate burnout risk scores (weekly, Monday only)
	if ed.Enabled(edition.ModIntelligence) {
		calculateBurnoutScores(ctx, queries, pool, logger)
	}

	// Detect manager blind spots (weekly, Monday only, after scorers)
	if ed.Enabled(edition.ModIntelligence) {
		detectManagerBlindSpots(ctx, queries, pool, logger)
	}

	// Snapshot score history + org aggregates (weekly, Monday only, after scorers)
	if ed.Enabled(edition.ModIntelligence) {
		snapshotScoreHistory(ctx, queries, pool, logger)
	}

	// Generate executive briefings (weekly, Monday only, after snapshots)
	if ed.Enabled(edition.ModIntelligence) {
		generateExecutiveBriefings(ctx, queries, aiProvider, logger)
	}

	// Generate compliance alerts (daily)
	generateComplianceAlerts(ctx, queries, pool, logger)

	// Official public holidays (Singapore: MOM's list on data.gov.sg), daily at 03:00
	if now := time.Now(); now.Hour() == 3 {
		if n, err := holiday.SyncAllOfficial(ctx, queries, sggov.New(), "SGP", now.Year(), now.Year()+1); err != nil {
			logger.Warn("official holiday sync failed", "error", err)
		} else if n > 0 {
			logger.Info("official holidays added", "count", n)
		}
	}

	// Auto-regularize probationary employees (daily)
	autoRegularize(ctx, queries, pool, logger)

	// Distribute pulse surveys (9 AM, frequency-gated)
	if ed.Enabled(edition.ModEngagement) {
		distributePulseSurveys(ctx, queries, pool, logger)
	}

	// Close expired pulse rounds (>7 days old)
	if ed.Enabled(edition.ModEngagement) {
		closeExpiredPulseRounds(ctx, queries, pool, logger)
	}

	// Process workflow auto-approvals
	if ed.Enabled(edition.ModIntelligence) {
		processAutoApprovals(ctx, queries, pool, workflowEngine, logger)
	}

	// Check approval SLAs (reminders, escalations, auto-actions)
	checkApprovalSLAs(ctx, queries, pool, logger)

	// Send proactive AI reminders (notifications)
	sendProactiveReminders(ctx, queries, logger)

	// Auto-run scheduled payrolls (6 AM, for companies with auto-run enabled)
	autoRunScheduledPayrolls(ctx, queries, pool, calculator, logger)

	// Auto-approve zero-anomaly payroll runs (hourly)
	autoApprovePayroll(ctx, queries, pool, logger)

	// Clear stale virtual office manual statuses (daily, idempotent)

}

func autoCloseAttendance(ctx context.Context, queries *store.Queries, logger *slog.Logger) {
	logger.Info("checking for open attendance records to auto-close")

	openRecords, err := queries.ListOpenAttendanceRecords(ctx)
	if err != nil {
		logger.Error("failed to list open attendance records", "error", err)
		return
	}

	if len(openRecords) == 0 {
		return
	}

	closed := 0
	for _, rec := range openRecords {
		if err := queries.AutoCloseAttendance(ctx, rec.ID); err != nil {
			logger.Error("failed to auto-close attendance",
				"id", rec.ID,
				"employee_id", rec.EmployeeID,
				"error", err,
			)
			continue
		}
		closed++
		logger.Info("auto-closed attendance record",
			"id", rec.ID,
			"employee_id", rec.EmployeeID,
			"clock_in", rec.ClockInAt.Time.Format(time.RFC3339),
		)
	}

	logger.Info("auto-close attendance completed", "total_open", len(openRecords), "closed", closed)
}

// grantFreeTokens grants monthly free tokens to eligible companies.
// Runs on the 1st of each month. Grants 1000 tokens to companies that
// haven't received a free grant this month.
func grantFreeTokens(ctx context.Context, queries *store.Queries, logger *slog.Logger) {
	now := time.Now()
	if now.Day() != 1 {
		return
	}

	logger.Info("running monthly free token grant")

	companies, err := queries.ListCompaniesForFreeGrant(ctx)
	if err != nil {
		logger.Error("failed to list companies for free grant", "error", err)
		return
	}

	if len(companies) == 0 {
		logger.Info("no companies eligible for free token grant")
		return
	}

	const freeTokens int64 = 1000
	granted := 0

	for _, companyID := range companies {
		if err := queries.GrantFreeTokens(ctx, store.GrantFreeTokensParams{
			CompanyID: companyID,
			Balance:   freeTokens,
		}); err != nil {
			logger.Error("failed to grant free tokens",
				"company_id", companyID,
				"error", err,
			)
			continue
		}
		granted++
		logger.Info("granted free tokens",
			"company_id", companyID,
			"tokens", freeTokens,
		)
	}

	logger.Info("monthly free token grant completed",
		"eligible", len(companies),
		"granted", granted,
	)
}

func numericToFloat(n pgtype.Numeric) float64 {
	if !n.Valid {
		return 0
	}
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}

func strPtr(s string) *string { return &s }
