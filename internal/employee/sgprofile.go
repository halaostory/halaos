package employee

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/halaostory/halaos/internal/sgid"
	"github.com/halaostory/halaos/internal/store"
	"github.com/halaostory/halaos/pkg/response"
)

// UpdateSGProfile sets the Singapore fields CPF and IRAS depend on:
// NRIC/FIN, residency (citizen / SPR / foreigner), date PR was granted and
// self-help group fund. The route checks the employee is in the caller's company.
func (h *Handler) UpdateSGProfile(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid employee ID")
		return
	}
	var req struct {
		NRICFIN   string  `json:"nric_fin"`
		Residency string  `json:"sg_residency"`
		PRSince   *string `json:"sg_pr_since"`
		SHG       string  `json:"sg_shg"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}
	p := store.UpdateEmployeeSGProfileParams{EmployeeID: id}
	if v := sgid.Normalize(req.NRICFIN); v != "" {
		if !sgid.ValidNRIC(v) {
			response.BadRequest(c, "That NRIC/FIN is not valid (check the letters and the last character)")
			return
		}
		p.NricFin = &v
	}
	switch req.Residency {
	case "":
	case "citizen", "spr", "foreigner":
		p.SgResidency = &req.Residency
	default:
		response.BadRequest(c, "Residency must be citizen, spr or foreigner")
		return
	}
	if req.PRSince != nil && *req.PRSince != "" {
		d, err := time.Parse("2006-01-02", (*req.PRSince)[:min(10, len(*req.PRSince))])
		if err != nil {
			response.BadRequest(c, "PR date must be YYYY-MM-DD")
			return
		}
		p.SgPrSince = pgtype.Date{Time: d, Valid: true}
	}
	if req.Residency == "spr" && !p.SgPrSince.Valid {
		response.BadRequest(c, "Enter the date PR was granted — CPF uses graduated rates in the first two years")
		return
	}
	switch req.SHG {
	case "", "none", "cdac", "mbmf", "sinda", "ecf":
		if req.SHG == "" {
			req.SHG = "none"
		}
		p.SgShg = &req.SHG
	default:
		response.BadRequest(c, "Self-help group must be none, cdac, mbmf, sinda or ecf")
		return
	}
	if err := h.queries.UpdateEmployeeSGProfile(c.Request.Context(), p); err != nil {
		h.logger.Error("failed to update SG profile", "error", err)
		response.InternalError(c, "Failed to update profile")
		return
	}
	response.OK(c, gin.H{"nric_fin": p.NricFin, "sg_residency": p.SgResidency, "sg_shg": p.SgShg, "sg_pr_since": req.PRSince})
}
