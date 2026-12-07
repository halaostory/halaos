<script setup lang="ts">
import JournalEntryModal from "../components/payroll/JournalEntryModal.vue";
import PayrollHistoryPanel from "../components/payroll/PayrollHistoryPanel.vue";
import PayoutModal from "../components/payroll/PayoutModal.vue";
import PaySchedulesPanel from "../components/payroll/PaySchedulesPanel.vue";
import { ref, h, computed, onMounted } from "vue";
import { useI18n } from "vue-i18n";
import {
  NDataTable,
  NButton,
  NSpace,
  NModal,
  NForm,
  NFormItem,
  NInput,
  NDatePicker,
  NSelect,
  NTag,
  NTabs,
  NTabPane,
  NInputNumber,
  NSwitch,
  NCard,
  NTimeline,
  NTimelineItem,
  NCheckbox,
  NDropdown,
  useMessage,
  useDialog,
  type DataTableColumns,
} from "naive-ui";
import { payrollAPI, exportAPI, thirteenthMonthAPI, performanceAPI, integrationAPI } from "../api/client";
import EmptyState from '../components/EmptyState.vue'
import { useCurrency } from "../composables/useCurrency";
import { useAuthStore } from "../stores/auth";

interface AnomalyItem {
  type: string;
  severity: "critical" | "high" | "medium" | "low";
  employee_id: number;
  employee_name: string;
  employee_no: string;
  description: string;
  current_value: number;
  expected_value?: number;
  deviation_pct?: number;
}

interface AnomalyReport {
  run_id: number;
  cycle_id: number;
  total_items: number;
  anomalies: AnomalyItem[];
  summary: { critical: number; high: number; medium: number; low: number };
}

interface ThirteenthMonthRecord {
  employee_name: string;
  employee_no: string;
  months_worked: number;
  total_basic_salary: number;
  thirteenth_month_amount: number;
  tax_exempt: number;
  taxable: number;
  status: string;
}

import { format } from "date-fns";

const { t } = useI18n();
const message = useMessage();
const dialog = useDialog();
const { formatCurrency } = useCurrency();
const authStore = useAuthStore();
const companyCountry = computed(() => authStore.user?.company_country || "PHL");
const isLKA = computed(() => companyCountry.value === "LKA");
const isUSA = computed(() => companyCountry.value === "USA");
const isSGP = computed(() => companyCountry.value === "SGP");

// Active tab
const activeTab = ref("cycles");

const data = ref<Record<string, unknown>[]>([]);
const loading = ref(false);

// Items Modal
const showItemsModal = ref(false);
const itemsLoading = ref(false);
const payrollItems = ref<Record<string, unknown>[]>([]);
const itemsTitle = ref("");
// When set, the items modal is the review step before approval.
const reviewCycle = ref<Record<string, unknown> | null>(null);
const approving = ref(false);

// Anomaly Modal
const showAnomalyModal = ref(false);
const flaggedCount = computed(() => payrollItems.value.filter((r: Record<string, unknown>) => r.needs_attention).length);
function renderVariance(r: Record<string, unknown>) {
  if (r.first_payroll) return h(NTag, { size: 'small', bordered: false, type: 'info' }, () => t('payroll.firstPayroll'));
  const pct = r.net_change_pct as number | null | undefined;
  if (pct === null || pct === undefined) return h('span', { style: 'opacity:.5' }, '—');
  const sign = pct > 0 ? '+' : '';
  return h('div', [
    h('span', { style: r.needs_attention ? 'color: var(--n-error-color, #d03050); font-weight: 600' : '' }, `${sign}${pct}%`),
    h('div', { style: 'font-size: 11px; opacity: .6' }, t('payroll.lastNet', { amt: formatCurrency(r.prev_net_pay) })),
  ]);
}
const anomalyLoading = ref(false);
const anomalyReport = ref<AnomalyReport | null>(null);
const anomalyTitle = ref("");

// Create Cycle Modal
const showCreateModal = ref(false);
const createLoading = ref(false);
const cycleForm = ref({
  name: "",
  period_start: null as number | null,
  period_end: null as number | null,
  pay_date: null as number | null,
  cycle_type: "regular",
  pay_schedule_id: null as number | null,
});
const scheduleOptions = ref<{ label: string; value: number }[]>([]);
async function loadScheduleOptions() {
  try {
    const res = (await payrollAPI.listSchedules()) as { data?: { id: number; name: string; is_default: boolean }[] };
    scheduleOptions.value = (res.data || []).map((s) => ({ label: s.name + (s.is_default ? " ★" : ""), value: s.id }));
  } catch { scheduleOptions.value = []; }
}

const cycleTypeOptions = computed(() => {
  const opts = [
    { label: t("payroll.typeRegular"), value: "regular" },
    { label: t("payroll.typeFinal"), value: "final_pay" },
  ];
  if (companyCountry.value === "PHL") {
    opts.splice(1, 0, { label: t("payroll.type13th"), value: "13th_month" });
  }
  return opts;
});

const statusColorMap: Record<string, string> = {
  draft: "default",
  processing: "warning",
  computed: "info",
  approved: "success",
  paid: "success",
  void: "error",
};

const columns: DataTableColumns = [
  { title: t("payroll.cycleName"), key: "name" },
  {
    title: t("payroll.period"),
    key: "period",
    width: 200,
    render(row) {
      const start = row.period_start as string;
      const end = row.period_end as string;
      try {
        const a = new Date(start), b = new Date(end);
        return a.getMonth() === b.getMonth() && a.getFullYear() === b.getFullYear()
          ? `${format(a, "MMM d")} – ${format(b, "d, yyyy")}`
          : `${format(a, "MMM d")} – ${format(b, "MMM d, yyyy")}`;
      } catch {
        return `${formatDate(start)} – ${formatDate(end)}`;
      }
    },
  },
  {
    title: t("payroll.payDate"),
    key: "pay_date",
    width: 120,
    render(row) {
      return formatDate(row.pay_date as string);
    },
  },
  { title: t("payroll.cycleType"), key: "cycle_type", width: 100 },
  {
    title: t("common.status"),
    key: "status",
    width: 110,
    render(row) {
      const status = row.status as string;
      return h(
        NTag,
        {
          type: (statusColorMap[status] || "default") as
            | "default"
            | "info"
            | "success"
            | "warning"
            | "error",
          size: "small",
        },
        () => status
      );
    },
  },
  {
    title: "",
    key: "actions",
    width: 230,
    align: "right",
    // Warp-style: one clear next step per pay run; everything else under "More".
    render(row) {
      const status = row.status as string;
      const locked = !!row.is_locked;
      const done = status === "computed" || status === "approved" || status === "paid";
      let primary: ReturnType<typeof h> | null = null;
      if (locked) {
        primary = h(NTag, { size: "small", round: true, bordered: false }, () => t("payroll.locked"));
      } else if (status === "draft") {
        primary = h(NButton, { size: "small", type: "primary", onClick: () => handleRunPayroll(row) }, () => t("payroll.run"));
      } else if (status === "computed") {
        primary = h(NButton, { size: "small", type: "primary", onClick: () => handleApprove(row) }, () => t("payroll.reviewApprove"));
      } else if (done) {
        primary = h(NButton, { size: "small", secondary: true, onClick: () => handleViewItems(row) }, () => t("payroll.viewItems"));
      }
      const more: { label: string; key: string; props?: Record<string, unknown> }[] = [];
      if (done || locked) {
        more.push({ label: t("payroll.viewItems"), key: "items" });
        more.push({ label: t("journal.button"), key: "journal" });
        if (status === "approved") more.push({ label: t("payout.menu"), key: "payout" });
        more.push({ label: t("payroll.bankFile"), key: "bank" });
        more.push({ label: "CSV", key: "csv" });
        more.push({ label: t("payroll.aiScan"), key: "scan" });
      }
      if (!locked && status === "draft") more.push({ label: t("common.approve"), key: "approve" });
      if (!locked && (status === "approved" || status === "paid")) more.push({ label: t("payroll.lock"), key: "lock" });
      if (locked) more.push({ label: t("payroll.unlock"), key: "unlock" });
      const onSelect = (k: string) => {
        if (k === "items") handleViewItems(row);
        else if (k === "journal") { journalCycle.value = row; journalOpen.value = true; }
        else if (k === "payout") { payoutCycle.value = Number(row.id); payoutOpen.value = true; }
        else if (k === "bank") handleExportBankFile(row);
        else if (k === "csv") handleExportCSV(row);
        else if (k === "scan") handleScanAnomalies(row);
        else if (k === "approve") handleApprove(row);
        else if (k === "lock") handleLock(row);
        else if (k === "unlock") handleUnlock(row);
      };
      const nodes: ReturnType<typeof h>[] = [];
      if (primary) nodes.push(primary);
      if (more.length) {
        nodes.push(h(NDropdown, { options: more, trigger: "click", onSelect }, () =>
          h(NButton, { size: "small", quaternary: true }, () => t("payroll.more") + " ▾")));
      }
      return h(NSpace, { size: "small", justify: "end", wrap: false }, () => nodes);
    },
  },
];

// Next pay run: the earliest regular cycle that is not paid yet.
const steps = ["calculate", "review", "approve", "paid"] as const;
const nextCycle = computed<Record<string, unknown> | null>(() => {
  const today = new Date();
  today.setDate(today.getDate() - 3);
  const open = data.value
    .filter((c) => c.cycle_type === "regular" && c.status !== "paid" && new Date(c.pay_date as string) >= today)
    .sort((a, b) => String(a.pay_date).localeCompare(String(b.pay_date)));
  return open[0] || null;
});
const stepIndex = computed(() => {
  const st = nextCycle.value?.status as string | undefined;
  return st === "computed" ? 1 : st === "approved" ? 3 : st === "paid" ? 4 : 0;
});
const daysToPay = computed(() => {
  if (!nextCycle.value) return 0;
  const d = new Date(nextCycle.value.pay_date as string).getTime() - new Date(new Date().toDateString()).getTime();
  return Math.round(d / 86400000);
});

function formatDate(d: string): string {
  if (!d) return "";
  try {
    return format(new Date(d), "yyyy-MM-dd");
  } catch {
    return d;
  }
}

async function fetchCycles() {
  loading.value = true;
  try {
    const resp = (await payrollAPI.listCycles({
      page: "1",
      limit: "50",
    })) as { success: boolean; data: Record<string, unknown>[] };
    data.value =
      resp.data || (resp as unknown as Record<string, unknown>[]);
  } catch {
    data.value = [];
  } finally {
    loading.value = false;
  }
}

// Accounting sync status
interface SyncStatus {
  connected: boolean;
  status: string;
  last_synced_at: string | null;
  provider: string;
  outbox: { pending: number; sent: number; failed: number; dead: number };
}
const syncStatus = ref<SyncStatus | null>(null);

async function fetchSyncStatus() {
  try {
    const res = (await integrationAPI.getAccountingSyncStatus()) as { data?: SyncStatus };
    syncStatus.value = res.data || (res as unknown as SyncStatus);
  } catch {
    syncStatus.value = null;
  }
}

onMounted(() => {
  // Back from connecting Xero / QuickBooks
  const q = new URLSearchParams(window.location.search);
  if (q.get("gl") === "connected") message.success(t("journal.connected"));
  if (q.get("gl_error")) message.error(q.get("gl_error") as string);
  fetchCycles();
  fetchSyncStatus();
});

async function handleCreateCycle() {
  if (
    !cycleForm.value.name ||
    !cycleForm.value.period_start ||
    !cycleForm.value.period_end ||
    !cycleForm.value.pay_date
  ) {
    message.warning(t("common.fillAllFields"));
    return;
  }
  if (cycleForm.value.period_end < cycleForm.value.period_start) {
    message.warning(t("payroll.endAfterStart"));
    return;
  }
  if (cycleForm.value.pay_date < cycleForm.value.period_end) {
    message.warning(t("payroll.payAfterEnd"));
    return;
  }
  createLoading.value = true;
  try {
    await payrollAPI.createCycle({
      name: cycleForm.value.name,
      period_start: format(
        new Date(cycleForm.value.period_start),
        "yyyy-MM-dd"
      ),
      period_end: format(
        new Date(cycleForm.value.period_end),
        "yyyy-MM-dd"
      ),
      pay_date: format(new Date(cycleForm.value.pay_date), "yyyy-MM-dd"),
      cycle_type: cycleForm.value.cycle_type,
      pay_schedule_id: cycleForm.value.pay_schedule_id ?? undefined,
    });
    showCreateModal.value = false;
    cycleForm.value = {
      name: "",
      period_start: null,
      period_end: null,
      pay_date: null,
      cycle_type: "regular",
      pay_schedule_id: null,
    };
    message.success(t("payroll.cycleCreated"));
    await fetchCycles();
  } catch (e: unknown) {
    const err = e as { data?: { error?: { message?: string } } };
    message.error(err.data?.error?.message || t("payroll.createFailed"));
  } finally {
    createLoading.value = false;
  }
}

async function handleRunPayroll(row: Record<string, unknown>) {
  dialog.warning({
    title: t("payroll.run"),
    content: t("payroll.runConfirm", { name: row.name }),
    positiveText: t("common.run"),
    negativeText: t("common.cancel"),
    onPositiveClick: async () => {
      try {
        await payrollAPI.runPayroll({ cycle_id: row.id as number });
        message.success(t("payroll.runStarted"));
        await fetchCycles();
      } catch (e: unknown) {
        const err = e as { data?: { error?: { message?: string } } };
        message.error(
          err.data?.error?.message || t("payroll.runFailed")
        );
      }
    },
  });
}

async function handleViewItems(row: Record<string, unknown>) {
  itemsTitle.value = String(row.name || "");
  itemsLoading.value = true;
  showItemsModal.value = true;
  try {
    const res = (await payrollAPI.listCycleItems(
      row.id as number
    )) as { data?: Record<string, unknown>[] };
    payrollItems.value = ((res.data ||
      (Array.isArray(res) ? res : [])) as Record<string, unknown>[]).map((r) => ({
      ...r,
      employee_name: r.employee_name || [r.first_name, r.last_name].filter(Boolean).join(" "),
    }));
  } catch {
    payrollItems.value = [];
  } finally {
    itemsLoading.value = false;
  }
}

// Bank file export
const showBankFileModal = ref(false);
const bankFileFormat = ref("generic");
const bankFileCycleId = ref(0);
const bankFormatOptions = computed(() => [
  { label: t("payroll.bankGeneric"), value: "generic" },
  { label: "UnionBank", value: "unionbank" },
  { label: "BDO", value: "bdo" },
  { label: "Landbank", value: "landbank" },
]);

function handleExportBankFile(row: Record<string, unknown>) {
  bankFileCycleId.value = row.id as number;
  bankFileFormat.value = "generic";
  showBankFileModal.value = true;
}

function downloadBankFile() {
  const url = exportAPI.payrollBankFile(bankFileCycleId.value, bankFileFormat.value);
  const token = localStorage.getItem("access_token");
  fetch(url, { headers: { Authorization: `Bearer ${token}` } })
    .then((res) => res.blob())
    .then((blob) => {
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = `bank_file_${bankFileFormat.value}_${bankFileCycleId.value}.csv`;
      a.click();
      URL.revokeObjectURL(a.href);
    })
    .catch(() => message.error(t("common.failed")));
  showBankFileModal.value = false;
}

async function handleLock(row: Record<string, unknown>) {
  try {
    await payrollAPI.lockCycle(row.id as number);
    message.success(t("payroll.cycleLocked"));
    await fetchCycles();
  } catch {
    message.error(t("common.failed"));
  }
}

async function handleUnlock(row: Record<string, unknown>) {
  try {
    await payrollAPI.unlockCycle(row.id as number);
    message.success(t("payroll.cycleUnlocked"));
    await fetchCycles();
  } catch {
    message.error(t("common.failed"));
  }
}

function handleExportCSV(row: Record<string, unknown>) {
  const url = exportAPI.payrollCSV(row.id as number);
  const token = localStorage.getItem("access_token");
  // Use fetch to add auth header, then download
  fetch(url, { headers: { Authorization: `Bearer ${token}` } })
    .then((res) => res.blob())
    .then((blob) => {
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = `payroll_${row.name || row.id}.csv`;
      a.click();
      URL.revokeObjectURL(a.href);
    })
    .catch(() => message.error(t("common.failed")));
}

const payoutOpen = ref(false);
const payoutCycle = ref<number | null>(null);
const journalOpen = ref(false);
const journalCycle = ref<Record<string, unknown> | null>(null);

async function handleScanAnomalies(row: Record<string, unknown>) {
  anomalyTitle.value = String(row.name || "");
  anomalyLoading.value = true;
  anomalyReport.value = null;
  showAnomalyModal.value = true;
  try {
    const res = (await payrollAPI.scanAnomalies(row.id as number)) as {
      data?: AnomalyReport;
    };
    anomalyReport.value = (res.data || res) as AnomalyReport;
  } catch {
    message.error(t("payroll.anomalyScanFailed"));
  } finally {
    anomalyLoading.value = false;
  }
}

const severityTagType: Record<
  string,
  "error" | "warning" | "info" | "default"
> = {
  critical: "error",
  high: "error",
  medium: "warning",
  low: "info",
};

async function handleApprove(row: Record<string, unknown>) {
  // Review first: show every line with its change since the last run.
  reviewCycle.value = row;
  await handleViewItems(row);
}

async function confirmApprove() {
  const row = reviewCycle.value;
  if (!row) return;
  approving.value = true;
  try {
    await payrollAPI.approveCycle(row.id as number);
    message.success(t("payroll.cycleApproved"));
    showItemsModal.value = false;
    reviewCycle.value = null;
    await fetchCycles();
  } catch (e: unknown) {
    const err = e as { data?: { error?: { message?: string } } };
    message.error(err.data?.error?.message || t("payroll.approveFailed"));
  } finally {
    approving.value = false;
  }
}

// --- 13th Month Pay ---
const thirteenthMonthYear = ref(new Date().getFullYear());
const thirteenthMonthData = ref<ThirteenthMonthRecord[]>([]);
const thirteenthMonthLoading = ref(false);
const thirteenthMonthCalculating = ref(false);

const thirteenthMonthColumns: DataTableColumns = [
  { title: t("payroll.thirteenth.employeeName"), key: "employee_name" },
  { title: t("employee.employeeNo"), key: "employee_no", width: 120 },
  {
    title: t("payroll.thirteenth.monthsWorked"),
    key: "months_worked",
    width: 120,
  },
  {
    title: t("payroll.thirteenth.totalBasic"),
    key: "total_basic_salary",
    width: 150,
    render(row) {
      return formatCurrency(row.total_basic_salary);
    },
  },
  {
    title: t("payroll.thirteenth.amount"),
    key: "thirteenth_month_amount",
    width: 160,
    render(row) {
      return formatCurrency(row.thirteenth_month_amount);
    },
  },
  {
    title: t("payroll.thirteenth.taxExempt"),
    key: "tax_exempt",
    width: 130,
    render(row) {
      return formatCurrency(row.tax_exempt);
    },
  },
  {
    title: t("payroll.thirteenth.taxable"),
    key: "taxable",
    width: 120,
    render(row) {
      return formatCurrency(row.taxable);
    },
  },
  {
    title: t("payroll.thirteenth.status"),
    key: "status",
    width: 110,
    render(row) {
      const status = row.status as string;
      return h(
        NTag,
        {
          type: (statusColorMap[status] || "default") as
            | "default"
            | "info"
            | "success"
            | "warning"
            | "error",
          size: "small",
        },
        () => status
      );
    },
  },
];

async function fetchThirteenthMonth() {
  thirteenthMonthLoading.value = true;
  try {
    const res = (await thirteenthMonthAPI.list({
      year: String(thirteenthMonthYear.value),
    })) as { success: boolean; data: ThirteenthMonthRecord[] };
    thirteenthMonthData.value = res.data || (res as unknown as ThirteenthMonthRecord[]);
  } catch {
    thirteenthMonthData.value = [];
  } finally {
    thirteenthMonthLoading.value = false;
  }
}

async function handleCalculateThirteenthMonth() {
  thirteenthMonthCalculating.value = true;
  try {
    await thirteenthMonthAPI.calculate({ year: thirteenthMonthYear.value });
    message.success(t("payroll.thirteenth.calculated"));
    await fetchThirteenthMonth();
  } catch {
    message.error(t("payroll.thirteenth.calculateFailed"));
  } finally {
    thirteenthMonthCalculating.value = false;
  }
}

function handleTabChange(tabName: string) {
  if (tabName === "thirteenth" && thirteenthMonthData.value.length === 0) {
    fetchThirteenthMonth();
  }
  if (tabName === "auto" && !autoConfigLoaded.value) {
    fetchAutoConfig();
    fetchAutoLogs();
  }
  if (tabName === "bonus" && bonusStructures.value.length === 0) {
    fetchBonusStructures();
    fetchReviewCycles();
  }
}

// === Auto-Payroll Config ===
const autoConfigLoaded = ref(false);
const autoConfigSaving = ref(false);
const autoConfig = ref({
  auto_run_enabled: false,
  days_before_pay: 2,
  auto_approve_enabled: false,
  max_auto_approve_amount: 0,
  notify_on_auto: true,
});
const autoLogs = ref<any[]>([]);
const autoLogsLoading = ref(false);

async function fetchAutoConfig() {
  try {
    const res = await payrollAPI.getAutoConfig();
    const d = (res as any)?.data ?? res;
    autoConfig.value = {
      auto_run_enabled: d.auto_run_enabled ?? false,
      days_before_pay: d.days_before_pay ?? 2,
      auto_approve_enabled: d.auto_approve_enabled ?? false,
      max_auto_approve_amount: parseFloat(d.max_auto_approve_amount) || 0,
      notify_on_auto: d.notify_on_auto ?? true,
    };
    autoConfigLoaded.value = true;
  } catch {
    message.error("Failed to load auto-payroll config");
  }
}

async function saveAutoConfig() {
  autoConfigSaving.value = true;
  try {
    await payrollAPI.updateAutoConfig(autoConfig.value);
    message.success(t("payroll.auto.saved"));
  } catch {
    message.error("Failed to save auto-payroll config");
  } finally {
    autoConfigSaving.value = false;
  }
}

async function fetchAutoLogs() {
  autoLogsLoading.value = true;
  try {
    const res = await payrollAPI.listAutoLogs();
    const d = (res as any)?.data ?? res;
    autoLogs.value = Array.isArray(d) ? d : [];
  } catch { /* ignore */ }
  finally {
    autoLogsLoading.value = false;
  }
}

const actionColor: Record<string, string> = {
  auto_run: 'info',
  auto_approve: 'success',
  auto_skipped: 'warning',
}

// === KPI Bonus ===
interface BonusStructure {
  id: number;
  name: string;
  description?: string;
  bonus_type: string;
  base_amount: string;
  base_type: string;
  rating_map: Record<string, number>;
  review_cycle_id?: number;
  review_cycle_name?: string;
  is_taxable: boolean;
  status: string;
  created_at: string;
}
interface BonusAllocation {
  id: number;
  employee_id: number;
  first_name: string;
  last_name: string;
  employee_no: string;
  rating?: number;
  multiplier: string;
  base_amount: string;
  final_amount: string;
  manual_override?: string;
  status: string;
}

const bonusStructures = ref<BonusStructure[]>([]);
const bonusStructuresLoading = ref(false);
const showCreateBonusModal = ref(false);
const createBonusLoading = ref(false);
const bonusForm = ref({
  name: "",
  description: "",
  bonus_type: "kpi",
  base_amount: 0,
  base_type: "fixed",
  rating_map: { "5": 1.5, "4": 1.2, "3": 1.0, "2": 0.5, "1": 0 } as Record<string, number>,
  review_cycle_id: null as number | null,
  is_taxable: true,
});

const reviewCycleOptions = ref<{ label: string; value: number }[]>([]);

const bonusTypeOptions = computed(() => [
  { label: t("payroll.bonus.kpi"), value: "kpi" },
  { label: t("payroll.bonus.fixed"), value: "fixed" },
  { label: t("payroll.bonus.percentage"), value: "percentage" },
]);
const baseTypeOptions = computed(() => [
  { label: t("payroll.bonus.fixed"), value: "fixed" },
  { label: t("payroll.bonus.basicSalaryPct"), value: "basic_salary_pct" },
]);

const bonusStatusColorMap: Record<string, string> = {
  draft: "default",
  active: "success",
  closed: "error",
  pending: "warning",
  approved: "success",
  paid: "info",
  cancelled: "error",
};

// Allocations modal
const showAllocationsModal = ref(false);
const allocationsLoading = ref(false);
const allocations = ref<BonusAllocation[]>([]);
const allocationsTitle = ref("");
const currentStructureId = ref(0);
const selectedAllocationIds = ref<number[]>([]);

async function fetchBonusStructures() {
  bonusStructuresLoading.value = true;
  try {
    const res = (await payrollAPI.listBonusStructures()) as { data?: BonusStructure[] };
    bonusStructures.value = res.data || (res as unknown as BonusStructure[]) || [];
  } catch {
    bonusStructures.value = [];
  } finally {
    bonusStructuresLoading.value = false;
  }
}

async function fetchReviewCycles() {
  try {
    const res = (await performanceAPI.listCycles()) as { data?: Array<{ id: number; name: string }> };
    const cycles = res.data || (res as unknown as Array<{ id: number; name: string }>) || [];
    reviewCycleOptions.value = cycles.map((c) => ({ label: c.name, value: c.id }));
  } catch {
    reviewCycleOptions.value = [];
  }
}

async function handleCreateBonusStructure() {
  if (!bonusForm.value.name) {
    message.warning(t("common.fillAllFields"));
    return;
  }
  createBonusLoading.value = true;
  try {
    await payrollAPI.createBonusStructure({
      name: bonusForm.value.name,
      description: bonusForm.value.description || undefined,
      bonus_type: bonusForm.value.bonus_type,
      base_amount: bonusForm.value.base_amount,
      base_type: bonusForm.value.base_type,
      rating_map: bonusForm.value.rating_map,
      review_cycle_id: bonusForm.value.review_cycle_id || undefined,
      is_taxable: bonusForm.value.is_taxable,
    });
    showCreateBonusModal.value = false;
    bonusForm.value = {
      name: "", description: "", bonus_type: "kpi", base_amount: 0, base_type: "fixed",
      rating_map: { "5": 1.5, "4": 1.2, "3": 1.0, "2": 0.5, "1": 0 } as Record<string, number>,
      review_cycle_id: null, is_taxable: true,
    };
    message.success(t("payroll.bonus.calculated"));
    await fetchBonusStructures();
  } catch (e: unknown) {
    const err = e as { data?: { error?: { message?: string } } };
    message.error(err.data?.error?.message || t("common.failed"));
  } finally {
    createBonusLoading.value = false;
  }
}

async function handleUpdateBonusStatus(row: BonusStructure, status: string) {
  try {
    await payrollAPI.updateBonusStructureStatus(row.id, status);
    message.success(t("common.save"));
    await fetchBonusStructures();
  } catch {
    message.error(t("common.failed"));
  }
}

async function handleViewAllocations(row: BonusStructure) {
  currentStructureId.value = row.id;
  allocationsTitle.value = row.name;
  allocationsLoading.value = true;
  showAllocationsModal.value = true;
  selectedAllocationIds.value = [];
  try {
    const res = (await payrollAPI.listBonusAllocations(row.id)) as { data?: BonusAllocation[] };
    allocations.value = res.data || (res as unknown as BonusAllocation[]) || [];
  } catch {
    allocations.value = [];
  } finally {
    allocationsLoading.value = false;
  }
}

async function handleCalculateBonus(row: BonusStructure) {
  dialog.info({
    title: t("payroll.bonus.calculate"),
    content: t("payroll.bonus.calculateConfirm"),
    positiveText: t("common.confirm"),
    negativeText: t("common.cancel"),
    onPositiveClick: async () => {
      try {
        await payrollAPI.calculateBonusAllocations(row.id);
        message.success(t("payroll.bonus.calculated"));
        await handleViewAllocations(row);
      } catch {
        message.error(t("common.failed"));
      }
    },
  });
}

function toggleAllocationSelection(id: number, checked: boolean) {
  if (checked) {
    if (!selectedAllocationIds.value.includes(id)) {
      selectedAllocationIds.value = [...selectedAllocationIds.value, id];
    }
  } else {
    selectedAllocationIds.value = selectedAllocationIds.value.filter((i) => i !== id);
  }
}

async function handleApproveSelected() {
  if (selectedAllocationIds.value.length === 0) return;
  try {
    await payrollAPI.approveBonusAllocations(selectedAllocationIds.value);
    message.success(t("payroll.bonus.approved"));
    selectedAllocationIds.value = [];
    // Refresh allocations
    const res = (await payrollAPI.listBonusAllocations(currentStructureId.value)) as { data?: BonusAllocation[] };
    allocations.value = res.data || (res as unknown as BonusAllocation[]) || [];
  } catch {
    message.error(t("common.failed"));
  }
}

function formatRatingMap(rm: Record<string, number>): string {
  if (!rm) return "-";
  return Object.entries(rm)
    .sort(([a], [b]) => Number(b) - Number(a))
    .map(([k, v]) => `${k}=${v}x`)
    .join(", ");
}
</script>

<template>
  <div>
    <!-- Accounting Sync Status -->
    <div v-if="syncStatus?.connected" style="margin-bottom: 12px; display: flex; align-items: center; gap: 8px;">
      <NTag :type="syncStatus.outbox.failed > 0 ? 'warning' : 'success'" size="small">
        {{ t('payroll.syncStatus') }}: {{ syncStatus.status }}
      </NTag>
      <NTag v-if="syncStatus.outbox.pending > 0" type="info" size="small">
        {{ t('payroll.syncPending') }}: {{ syncStatus.outbox.pending }}
      </NTag>
      <NTag v-if="syncStatus.outbox.failed > 0" type="error" size="small">
        {{ t('payroll.syncFailed') }}: {{ syncStatus.outbox.failed }}
      </NTag>
      <span v-if="syncStatus.last_synced_at" style="font-size: 12px; opacity: 0.6;">
        {{ t('payroll.lastSynced') }}: {{ new Date(syncStatus.last_synced_at).toLocaleString() }}
      </span>
    </div>
    <NTabs type="line" :value="activeTab" @update:value="(v: string) => { activeTab = v; handleTabChange(v); }">
      <!-- Tab 1: Payroll Cycles (existing content) -->
      <NTabPane name="cycles" :tab="t('payroll.title')">
        <!-- Next pay run (Warp-style: one clear next step) -->
        <section v-if="nextCycle" class="pr-hero">
          <div class="pr-hero-main">
            <div class="pr-eyebrow">{{ t("payroll.nextRun") }}</div>
            <div class="pr-hero-title">{{ nextCycle.name }}</div>
            <div class="pr-hero-sub">
              {{ formatDate(nextCycle.period_start as string) }} – {{ formatDate(nextCycle.period_end as string) }} ·
              {{ t("payroll.payDate") }} {{ formatDate(nextCycle.pay_date as string) }}
            </div>
            <ol class="pr-steps">
              <li v-for="(st, i) in steps" :key="st" :class="{ done: i < stepIndex, current: i === stepIndex }">
                <span class="pr-dot">{{ i < stepIndex ? "✓" : i + 1 }}</span>{{ t("payroll.step_" + st) }}
              </li>
            </ol>
          </div>
          <div class="pr-hero-side">
            <div class="pr-days">{{ Math.max(daysToPay, 0) }}</div>
            <div class="pr-days-label">{{ daysToPay === 0 ? t("home.payToday") : t("home.daysToPayday") }}</div>
            <NButton v-if="nextCycle.status === 'draft' && !nextCycle.is_locked" type="primary" @click="handleRunPayroll(nextCycle)">{{ t("payroll.run") }}</NButton>
            <NButton v-else-if="nextCycle.status === 'computed'" type="primary" @click="handleApprove(nextCycle)">{{ t("payroll.reviewApprove") }}</NButton>
            <NButton v-else secondary @click="handleViewItems(nextCycle)">{{ t("payroll.viewItems") }}</NButton>
          </div>
        </section>
        <NSpace justify="space-between" align="center" style="margin: 8px 0 12px">
          <h3 style="margin: 0">{{ t("payroll.allRuns") }}</h3>
          <NButton @click="loadScheduleOptions(); showCreateModal = true">{{ t("payroll.createCycle") }}</NButton>
        </NSpace>
        <NDataTable :columns="columns" :data="data" :loading="loading" />
      </NTabPane>

      <NTabPane name="history" :tab="t('payrollHistory.tab')">
        <PayrollHistoryPanel />
      </NTabPane>

      <NTabPane name="schedules" :tab="t('paySchedules.title')">
        <PaySchedulesPanel />
      </NTabPane>

      <!-- Tab 2: 13th Month Pay (PHL only) -->
      <NTabPane v-if="companyCountry === 'PHL'" name="thirteenth" :tab="t('payroll.thirteenth.title')">
        <NSpace justify="space-between" style="margin-bottom: 16px">
          <h2>{{ t("payroll.thirteenth.title") }}</h2>
          <NSpace align="center">
            <span>{{ t("payroll.thirteenth.year") }}:</span>
            <NInputNumber
              v-model:value="thirteenthMonthYear"
              :min="2000"
              :max="2099"
              style="width: 120px"
            />
            <NButton
              type="primary"
              :loading="thirteenthMonthCalculating"
              @click="handleCalculateThirteenthMonth"
            >
              {{ t("payroll.thirteenth.calculate") }}
            </NButton>
          </NSpace>
        </NSpace>
        <NDataTable
          :columns="thirteenthMonthColumns"
          :data="thirteenthMonthData"
          :loading="thirteenthMonthLoading"
        />
      </NTabPane>

      <!-- Tab 3: Auto-Payroll Settings -->
      <NTabPane name="auto" :tab="t('payroll.auto.title')">
        <div style="max-width: 700px;">
          <h2 style="margin-bottom: 16px;">{{ t('payroll.auto.title') }}</h2>
          <p style="opacity: 0.6; margin-bottom: 24px;">{{ t('payroll.auto.subtitle') }}</p>

          <NCard :title="t('payroll.auto.autoRun')" style="margin-bottom: 16px;">
            <NForm label-placement="left" label-width="220">
              <NFormItem :label="t('payroll.auto.enableAutoRun')">
                <NSwitch v-model:value="autoConfig.auto_run_enabled" />
              </NFormItem>
              <NFormItem v-if="autoConfig.auto_run_enabled" :label="t('payroll.auto.daysBefore')">
                <NInputNumber v-model:value="autoConfig.days_before_pay" :min="1" :max="14" style="width: 120px;" />
              </NFormItem>
            </NForm>
          </NCard>

          <NCard :title="t('payroll.auto.autoApprove')" style="margin-bottom: 16px;">
            <NForm label-placement="left" label-width="220">
              <NFormItem :label="t('payroll.auto.enableAutoApprove')">
                <NSwitch v-model:value="autoConfig.auto_approve_enabled" />
              </NFormItem>
              <NFormItem v-if="autoConfig.auto_approve_enabled" :label="t('payroll.auto.maxAmount')">
                <NInputNumber v-model:value="autoConfig.max_auto_approve_amount" :min="0" :step="10000" style="width: 200px;">
                  <template #prefix>PHP</template>
                </NInputNumber>
              </NFormItem>
              <NFormItem v-if="autoConfig.auto_approve_enabled">
                <template #label>
                  <span style="font-size: 12px; opacity: 0.6;">{{ t('payroll.auto.maxAmountHint') }}</span>
                </template>
              </NFormItem>
            </NForm>
          </NCard>

          <NCard :title="t('payroll.auto.notifications')" style="margin-bottom: 16px;">
            <NForm label-placement="left" label-width="220">
              <NFormItem :label="t('payroll.auto.notifyAdmins')">
                <NSwitch v-model:value="autoConfig.notify_on_auto" />
              </NFormItem>
            </NForm>
          </NCard>

          <NButton type="primary" :loading="autoConfigSaving" @click="saveAutoConfig" style="margin-bottom: 32px;">
            {{ t('payroll.auto.save') }}
          </NButton>

          <!-- Auto-Payroll Activity Log -->
          <h3 style="margin-bottom: 12px;">{{ t('payroll.auto.activityLog') }}</h3>
          <EmptyState
            v-if="autoLogs.length === 0 && !autoLogsLoading"
            icon="💰"
            :title="t('emptyState.payslips.title')"
            :description="t('emptyState.payslips.desc')"
          />
          <NTimeline v-else>
            <NTimelineItem
              v-for="log in autoLogs"
              :key="log.id"
              :type="(actionColor[log.action] || 'default') as 'default' | 'info' | 'success' | 'warning' | 'error'"
              :title="t('payroll.auto.action_' + log.action)"
              :content="log.detail || ''"
              :time="new Date(log.created_at).toLocaleString()"
            />
          </NTimeline>
        </div>
      </NTabPane>
      <!-- Tab 4: KPI Bonus -->
      <NTabPane name="bonus" :tab="t('payroll.bonus.title')">
        <NSpace justify="space-between" style="margin-bottom: 16px">
          <h2>{{ t("payroll.bonus.structures") }}</h2>
          <NButton type="primary" @click="showCreateBonusModal = true; fetchReviewCycles()">
            {{ t("payroll.bonus.createStructure") }}
          </NButton>
        </NSpace>
        <NDataTable
          :columns="[
            { title: t('payroll.bonus.name'), key: 'name' },
            { title: t('payroll.bonus.type'), key: 'bonus_type', width: 100 },
            {
              title: t('payroll.bonus.baseAmount'),
              key: 'base_amount',
              width: 130,
              render: (r: Record<string, unknown>) => formatCurrency(r.base_amount) + (r.base_type === 'basic_salary_pct' ? '%' : ''),
            },
            { title: t('payroll.bonus.reviewCycle'), key: 'review_cycle_name', width: 180,
              render: (r: Record<string, unknown>) => (r.review_cycle_name as string) || t('payroll.bonus.noReviewCycle'),
            },
            {
              title: t('payroll.bonus.ratingMap'),
              key: 'rating_map',
              width: 220,
              render: (r: Record<string, unknown>) => formatRatingMap(r.rating_map as Record<string, number>),
            },
            {
              title: t('payroll.bonus.status'),
              key: 'status',
              width: 100,
              render: (r: Record<string, unknown>) =>
                h(NTag, { type: (bonusStatusColorMap[r.status as string] || 'default') as 'default'|'info'|'success'|'warning'|'error', size: 'small' }, () => r.status as string),
            },
            {
              title: t('common.actions'),
              key: 'actions',
              width: 300,
              render: (r: Record<string, unknown>) => {
                const btns: ReturnType<typeof h>[] = [];
                btns.push(h(NButton, { size: 'small', onClick: () => handleViewAllocations(r as unknown as BonusStructure) }, () => t('payroll.bonus.viewAllocations')));
                if ((r as unknown as BonusStructure).review_cycle_id) {
                  btns.push(h(NButton, { size: 'small', type: 'primary', onClick: () => handleCalculateBonus(r as unknown as BonusStructure) }, () => t('payroll.bonus.calculate')));
                }
                if (r.status === 'draft') {
                  btns.push(h(NButton, { size: 'small', type: 'success', onClick: () => handleUpdateBonusStatus(r as unknown as BonusStructure, 'active') }, () => t('payroll.bonus.activate')));
                }
                if (r.status === 'active') {
                  btns.push(h(NButton, { size: 'small', type: 'error', onClick: () => handleUpdateBonusStatus(r as unknown as BonusStructure, 'closed') }, () => t('payroll.bonus.close')));
                }
                return h(NSpace, { size: 'small' }, () => btns);
              },
            },
          ]"
          :data="bonusStructures"
          :loading="bonusStructuresLoading"
        />
      </NTabPane>
    </NTabs>

    <!-- Create Bonus Structure Modal -->
    <NModal
      v-model:show="showCreateBonusModal"
      preset="card"
      :title="t('payroll.bonus.createStructure')"
      style="width: 600px"
    >
      <NForm label-placement="left" label-width="140">
        <NFormItem :label="t('payroll.bonus.name')" required>
          <NInput v-model:value="bonusForm.name" />
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.description')">
          <NInput v-model:value="bonusForm.description" type="textarea" :rows="2" />
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.type')">
          <NSelect v-model:value="bonusForm.bonus_type" :options="bonusTypeOptions" />
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.baseAmount')">
          <NInputNumber v-model:value="bonusForm.base_amount" :min="0" style="width: 100%" />
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.baseType')">
          <NSelect v-model:value="bonusForm.base_type" :options="baseTypeOptions" />
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.reviewCycle')">
          <NSelect
            v-model:value="bonusForm.review_cycle_id"
            :options="reviewCycleOptions"
            clearable
            :placeholder="t('payroll.bonus.selectReviewCycle')"
          />
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.ratingMap')">
          <div style="width: 100%">
            <div style="font-size: 12px; opacity: 0.6; margin-bottom: 8px">{{ t('payroll.bonus.ratingMapHint') }}</div>
            <NSpace vertical>
              <NSpace v-for="r in [5, 4, 3, 2, 1]" :key="r" align="center">
                <NTag size="small">{{ t('payroll.bonus.rating') }} {{ r }}</NTag>
                <NInputNumber
                  :value="bonusForm.rating_map[String(r)]"
                  @update:value="(v: number | null) => bonusForm.rating_map[String(r)] = v ?? 0"
                  :min="0" :max="10" :step="0.1"
                  style="width: 100px"
                />
                <span style="font-size: 12px; opacity: 0.6">x</span>
              </NSpace>
            </NSpace>
          </div>
        </NFormItem>
        <NFormItem :label="t('payroll.bonus.isTaxable')">
          <NSwitch v-model:value="bonusForm.is_taxable" />
        </NFormItem>
        <NFormItem>
          <NSpace>
            <NButton type="primary" :loading="createBonusLoading" @click="handleCreateBonusStructure">
              {{ t("common.create") }}
            </NButton>
            <NButton @click="showCreateBonusModal = false">{{ t("common.cancel") }}</NButton>
          </NSpace>
        </NFormItem>
      </NForm>
    </NModal>

    <!-- Bonus Allocations Modal -->
    <NModal
      v-model:show="showAllocationsModal"
      preset="card"
      :title="t('payroll.bonus.allocations') + ' - ' + allocationsTitle"
      style="width: 950px"
    >
      <NSpace justify="end" style="margin-bottom: 12px">
        <NButton
          type="success"
          size="small"
          :disabled="selectedAllocationIds.length === 0"
          @click="handleApproveSelected"
        >
          {{ t("payroll.bonus.approveSelected") }} ({{ selectedAllocationIds.length }})
        </NButton>
      </NSpace>
      <EmptyState
        v-if="allocations.length === 0 && !allocationsLoading"
        icon="💰"
        :title="t('emptyState.payslips.title')"
        :description="t('emptyState.payslips.desc')"
      />
      <NDataTable
        v-else
        :columns="[
          {
            title: '',
            key: 'select',
            width: 40,
            render: (r: Record<string, unknown>) =>
              (r as unknown as BonusAllocation).status === 'pending'
                ? h(NCheckbox, {
                    checked: selectedAllocationIds.includes((r as unknown as BonusAllocation).id),
                    'onUpdate:checked': (v: boolean) => toggleAllocationSelection((r as unknown as BonusAllocation).id, v),
                  })
                : null,
          },
          {
            title: t('payroll.bonus.employeeName'),
            key: 'employee_name',
            render: (r: Record<string, unknown>) => `${(r as unknown as BonusAllocation).first_name} ${(r as unknown as BonusAllocation).last_name}`,
          },
          { title: t('payroll.bonus.employeeNo'), key: 'employee_no', width: 100 },
          { title: t('payroll.bonus.rating'), key: 'rating', width: 80 },
          {
            title: t('payroll.bonus.multiplier'),
            key: 'multiplier',
            width: 90,
            render: (r: Record<string, unknown>) => `${r.multiplier}x`,
          },
          {
            title: t('payroll.bonus.baseAmountLabel'),
            key: 'base_amount',
            width: 120,
            render: (r: Record<string, unknown>) => formatCurrency(r.base_amount),
          },
          {
            title: t('payroll.bonus.finalAmount'),
            key: 'final_amount',
            width: 130,
            render: (r: Record<string, unknown>) => formatCurrency(r.manual_override || r.final_amount),
          },
          {
            title: t('payroll.bonus.status'),
            key: 'status',
            width: 100,
            render: (r: Record<string, unknown>) =>
              h(NTag, { type: (bonusStatusColorMap[r.status as string] || 'default') as 'default'|'info'|'success'|'warning'|'error', size: 'small' }, () => r.status as string),
          },
        ]"
        :data="allocations"
        :loading="allocationsLoading"
        size="small"
      />
    </NModal>

    <NModal
      v-model:show="showCreateModal"
      preset="card"
      :title="t('payroll.createPayrollCycle')"
      style="width: 500px"
    >
      <NForm label-placement="left" label-width="120">
        <NFormItem :label="t('payroll.cycleName')" required>
          <NInput v-model:value="cycleForm.name" />
        </NFormItem>
        <NFormItem :label="t('payroll.periodStart')" required>
          <NDatePicker
            v-model:value="cycleForm.period_start"
            type="date"
            style="width: 100%"
          />
        </NFormItem>
        <NFormItem :label="t('payroll.periodEnd')" required>
          <NDatePicker
            v-model:value="cycleForm.period_end"
            type="date"
            style="width: 100%"
          />
        </NFormItem>
        <NFormItem :label="t('payroll.payDate')" required>
          <NDatePicker
            v-model:value="cycleForm.pay_date"
            type="date"
            style="width: 100%"
          />
        </NFormItem>
        <NFormItem :label="t('payroll.cycleType')">
          <NSelect
            v-model:value="cycleForm.cycle_type"
            :options="cycleTypeOptions"
          />
        </NFormItem>
        <NFormItem v-if="scheduleOptions.length" :label="t('paySchedules.title')">
          <NSelect
            v-model:value="cycleForm.pay_schedule_id"
            clearable
            :placeholder="t('paySchedules.defaultSchedule')"
            :options="scheduleOptions"
          />
        </NFormItem>
        <NFormItem>
          <NSpace>
            <NButton
              type="primary"
              :loading="createLoading"
              @click="handleCreateCycle"
              >{{ t("common.create") }}</NButton
            >
            <NButton @click="showCreateModal = false">{{
              t("common.cancel")
            }}</NButton>
          </NSpace>
        </NFormItem>
      </NForm>
    </NModal>

    <!-- Anomaly Report Modal -->
    <NModal
      v-model:show="showAnomalyModal"
      preset="card"
      :title="t('payroll.anomalyReport') + ' - ' + anomalyTitle"
      style="width: 900px"
    >
      <template v-if="anomalyLoading">
        <div style="text-align: center; padding: 40px">
          {{ t("common.loading") }}
        </div>
      </template>
      <template v-else-if="anomalyReport">
        <NSpace
          style="margin-bottom: 16px"
          align="center"
        >
          <NTag v-if="anomalyReport.summary.critical > 0" type="error" size="small">
            {{ t("payroll.critical") }}: {{ anomalyReport.summary.critical }}
          </NTag>
          <NTag v-if="anomalyReport.summary.high > 0" type="error" size="small">
            {{ t("payroll.highSeverity") }}: {{ anomalyReport.summary.high }}
          </NTag>
          <NTag v-if="anomalyReport.summary.medium > 0" type="warning" size="small">
            {{ t("payroll.mediumSeverity") }}: {{ anomalyReport.summary.medium }}
          </NTag>
          <NTag v-if="anomalyReport.summary.low > 0" type="info" size="small">
            {{ t("payroll.lowSeverity") }}: {{ anomalyReport.summary.low }}
          </NTag>
          <NTag v-if="anomalyReport.anomalies.length === 0" type="success" size="small">
            {{ t("payroll.noAnomalies") }}
          </NTag>
          <span style="color: var(--text-color-3); font-size: 13px">
            {{ t("payroll.totalItems") }}: {{ anomalyReport.total_items }}
          </span>
        </NSpace>
        <NDataTable
          v-if="anomalyReport.anomalies.length > 0"
          :columns="[
            {
              title: t('common.status'),
              key: 'severity',
              width: 90,
              render: (r: Record<string, unknown>) =>
                h(NTag, { type: severityTagType[r.severity as string] || 'default', size: 'small' }, () => r.severity as string),
            },
            { title: t('employee.name'), key: 'employee_name', width: 140 },
            { title: t('employee.employeeNo'), key: 'employee_no', width: 90 },
            { title: t('common.type'), key: 'type', width: 160 },
            { title: t('payroll.anomalyDescription'), key: 'description' },
          ]"
          :data="anomalyReport.anomalies"
          size="small"
          max-height="400"
        />
      </template>
    </NModal>

    <!-- Bank File Export Modal -->
    <NModal
      v-model:show="showBankFileModal"
      preset="card"
      :title="t('payroll.bankFile')"
      style="width: 400px"
    >
      <NForm label-placement="top">
        <NFormItem :label="t('payroll.bankFormat')">
          <NSelect v-model:value="bankFileFormat" :options="bankFormatOptions" />
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showBankFileModal = false">{{ t("common.cancel") }}</NButton>
          <NButton type="primary" @click="downloadBankFile">{{ t("common.confirm") }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <!-- Payroll Items Modal -->
    <NModal
      v-model:show="showItemsModal"
      preset="card"
      :title="(reviewCycle ? t('payroll.reviewTitle') : t('payroll.viewItems')) + ' - ' + itemsTitle"
      @after-leave="reviewCycle = null"
      style="width: min(1240px, 96vw)"
    >
      <NDataTable
        :columns="[
          { title: t('employee.name'), key: 'employee_name', width: 170, fixed: 'left' },
          {
            title: t('employee.employeeNo'),
            key: 'employee_no',
            width: 100,
          },
          {
            title: t('payroll.netPay'),
            key: 'net_pay',
            width: 120,
            render: (r: Record<string, unknown>) => h('strong', formatCurrency(r.net_pay)),
          },
          {
            title: t('payroll.vsLastRun'),
            key: 'net_change_pct',
            width: 130,
            sorter: (a: Record<string, unknown>, b: Record<string, unknown>) => Math.abs(Number(a.net_change_pct ?? 0)) - Math.abs(Number(b.net_change_pct ?? 0)),
            render: renderVariance,
          },
          {
            title: t('payroll.basicPay'),
            key: 'basic_pay',
            width: 110,
            render: (r: Record<string, unknown>) => formatCurrency(r.basic_pay),
          },
          {
            title: t('payroll.grossPay'),
            key: 'gross_pay',
            width: 110,
            render: (r: Record<string, unknown>) => formatCurrency(r.gross_pay),
          },
          {
            title: t('payroll.nightDiff'),
            key: 'night_diff',
            width: 100,
            render: (r: Record<string, unknown>) => formatCurrency(r.night_diff),
          },
          {
            title: t('payroll.holidayPay'),
            key: 'holiday_pay',
            width: 100,
            render: (r: Record<string, unknown>) => formatCurrency(r.holiday_pay),
          },
          ...(isUSA ? [
            { title: t('payroll.usa.federalTax'), key: 'federal_tax', width: 110, render: (r: Record<string, unknown>) => formatCurrency(r.federal_tax) },
            { title: t('payroll.usa.socialSecurityEE'), key: 'social_security_ee', width: 100, render: (r: Record<string, unknown>) => formatCurrency(r.social_security_ee) },
            { title: t('payroll.usa.medicareEE'), key: 'medicare_ee', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.medicare_ee) },
            { title: t('payroll.usa.stateTax'), key: 'state_tax', width: 100, render: (r: Record<string, unknown>) => formatCurrency(r.state_tax) },
            { title: t('payroll.usa.pretaxDeductions'), key: 'pretax_deductions', width: 120, render: (r: Record<string, unknown>) => formatCurrency(r.pretax_deductions) },
          ] : isSGP ? [
            { title: t('sg.cpfEE'), key: 'cpf_ee', width: 100, render: (r: Record<string, unknown>) => formatCurrency(r.cpf_ee) },
            { title: t('sg.cpfER'), key: 'cpf_er', width: 100, render: (r: Record<string, unknown>) => formatCurrency(r.cpf_er) },
            { title: t('sg.sdl'), key: 'sdl', width: 80, render: (r: Record<string, unknown>) => formatCurrency(r.sdl) },
            { title: t('sg.shgAmt'), key: 'shg', width: 80, render: (r: Record<string, unknown>) => formatCurrency(r.shg) },
          ] : isLKA ? [
            { title: 'EPF (EE)', key: 'epf_ee', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.epf_ee) },
            { title: 'EPF (ER)', key: 'epf_er', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.epf_er) },
            { title: 'ETF (ER)', key: 'etf_er', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.etf_er) },
          ] : [
            { title: t('compliance.sss'), key: 'sss_ee', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.sss_ee) },
            { title: t('compliance.philhealth'), key: 'philhealth_ee', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.philhealth_ee) },
            { title: t('compliance.pagibig'), key: 'pagibig_ee', width: 90, render: (r: Record<string, unknown>) => formatCurrency(r.pagibig_ee) },
          ]),
          {
            title: t('payroll.deductions'),
            key: 'withholding_tax',
            width: 90,
            render: (r: Record<string, unknown>) =>
              formatCurrency(r.withholding_tax),
          },
        ]"
        :data="payrollItems"
        :loading="itemsLoading"
        :row-class-name="(r: Record<string, unknown>) => (r.needs_attention ? 'row-attention' : '')"
        :scroll-x="1350"
        size="small"
      />
      <p v-if="flaggedCount > 0" class="variance-note">{{ t('payroll.varianceNote', { n: flaggedCount }, flaggedCount) }}</p>
      <template v-if="reviewCycle" #footer>
        <NSpace justify="end" align="center">
          <span class="variance-note">{{ t('payroll.reviewSummary', { n: payrollItems.length, flagged: flaggedCount }, payrollItems.length) }}</span>
          <NButton @click="showItemsModal = false">{{ t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="approving" :disabled="itemsLoading || !payrollItems.length" @click="confirmApprove">{{ t('payroll.approvePayroll') }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
  <PayoutModal v-model:show="payoutOpen" :cycle-id="payoutCycle" />
  <JournalEntryModal v-model:show="journalOpen" :cycle-id="journalCycle ? Number(journalCycle.id) : null" :title="String(journalCycle?.name || '')" />
</template>

<style scoped>
.variance-note { margin-top: 8px; font-size: 12px; opacity: .75; }
:deep(.row-attention td) { background: rgba(208, 48, 80, .06) !important; }
.pr-hero { display: flex; justify-content: space-between; gap: 24px; flex-wrap: wrap; border: 1px solid rgba(128,128,128,.18); border-radius: 12px; padding: 20px; margin: 4px 0 20px; background: linear-gradient(135deg, rgba(32,128,240,.06), rgba(24,160,88,.05)); }
.pr-eyebrow { font-size: 12px; text-transform: uppercase; letter-spacing: .05em; opacity: .6; }
.pr-hero-title { font-size: 22px; font-weight: 650; margin: 2px 0; }
.pr-hero-sub { font-size: 13px; opacity: .7; }
.pr-steps { list-style: none; display: flex; gap: 18px; padding: 0; margin: 16px 0 0; flex-wrap: wrap; font-size: 13px; }
.pr-steps li { display: flex; align-items: center; gap: 6px; opacity: .55; }
.pr-steps li.done, .pr-steps li.current { opacity: 1; }
.pr-steps li.current { font-weight: 600; }
.pr-dot { width: 22px; height: 22px; border-radius: 50%; display: inline-flex; align-items: center; justify-content: center; font-size: 12px; border: 1px solid rgba(128,128,128,.4); }
.pr-steps li.done .pr-dot { background: #18a058; color: #fff; border-color: #18a058; }
.pr-steps li.current .pr-dot { background: #2080f0; color: #fff; border-color: #2080f0; }
.pr-hero-side { display: flex; flex-direction: column; align-items: flex-end; gap: 6px; }
.pr-days { font-size: 36px; font-weight: 700; line-height: 1; }
.pr-days-label { font-size: 12px; opacity: .65; }
</style>
