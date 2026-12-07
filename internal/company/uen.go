package company

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/halaostory/halaos/internal/sggov"
	"github.com/halaostory/halaos/internal/sgid"
	"github.com/halaostory/halaos/pkg/response"
)

// LookupUEN checks a Singapore UEN against the public UEN register on
// data.gov.sg and returns the registered name, status and address.
func (h *Handler) LookupUEN(c *gin.Context) {
	uen := sgid.Normalize(c.Query("uen"))
	if !sgid.ValidUEN(uen) {
		response.BadRequest(c, "That is not a valid UEN format")
		return
	}
	src := h.uen
	if src == nil {
		src = sggov.New()
	}
	e, err := src.LookupUEN(c.Request.Context(), uen)
	if errors.Is(err, sggov.ErrNotFound) {
		response.NotFound(c, "No entity with this UEN in the public register")
		return
	}
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.OK(c, gin.H{"entity": e, "registered": e.Registered()})
}
