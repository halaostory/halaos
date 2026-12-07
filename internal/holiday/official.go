package holiday

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/halaostory/halaos/internal/auth"
	"github.com/halaostory/halaos/internal/sggov"
	"github.com/halaostory/halaos/internal/store"
	"github.com/halaostory/halaos/pkg/response"
)

// OfficialSource lists a government's gazetted public holidays.
type OfficialSource interface {
	Holidays(ctx context.Context, year int) ([]sggov.Holiday, error)
}

// SyncOfficial adds the official public holidays of a year that the company
// does not have yet (by date) and returns how many were added. Holidays the
// company edited or added itself are left alone.
func SyncOfficial(ctx context.Context, q *store.Queries, src OfficialSource, companyID int64, year int) (int, error) {
	hs, err := src.Holidays(ctx, year)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, h := range hs {
		n, err := q.InsertHolidayIfMissing(ctx, store.InsertHolidayIfMissingParams{
			CompanyID: companyID, Name: h.Name, HolidayDate: h.Date, Year: int32(year),
		})
		if err != nil {
			return added, err
		}
		added += int(n)
	}
	return added, nil
}

// officialSources maps a company country to its holiday source.
func officialSource(country string) OfficialSource {
	if country == "SGP" {
		return sggov.New()
	}
	return nil
}

// SyncOfficialHandler adds the official public holidays for a year
// (Singapore: MOM's list on data.gov.sg).
func (h *Handler) SyncOfficialHandler(c *gin.Context) {
	ctx := c.Request.Context()
	companyID := auth.GetCompanyID(c)
	year, err := strconv.Atoi(c.DefaultQuery("year", strconv.Itoa(time.Now().Year())))
	if err != nil || year < 2000 || year > 2100 {
		response.BadRequest(c, "Invalid year")
		return
	}
	co, err := h.queries.GetCompanyByID(ctx, companyID)
	if err != nil {
		response.InternalError(c, "Failed to load company")
		return
	}
	src := h.official
	if src == nil {
		src = officialSource(co.Country)
	}
	if src == nil {
		response.BadRequest(c, "No official holiday source for this country yet — add holidays manually")
		return
	}
	added, err := SyncOfficial(ctx, h.queries, src, companyID, year)
	if errors.Is(err, sggov.ErrNotFound) {
		response.BadRequest(c, "The official holidays for "+strconv.Itoa(year)+" have not been published yet")
		return
	}
	if err != nil {
		h.logger.Warn("holiday sync failed", "company_id", companyID, "error", err)
		response.BadRequest(c, "Could not fetch the official holidays: "+err.Error())
		return
	}
	response.OK(c, gin.H{"added": added, "year": year})
}

// SyncAllOfficial runs the sync for every company in a country that has a
// source (used by the worker once a day, for this year and next).
func SyncAllOfficial(ctx context.Context, q *store.Queries, src OfficialSource, country string, years ...int) (int, error) {
	companies, err := q.ListAllCompanies(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, y := range years {
		var cached []sggov.Holiday
		fetched := false
		for _, co := range companies {
			if co.Country != country {
				continue
			}
			if !fetched {
				fetched = true
				if cached, err = src.Holidays(ctx, y); err != nil {
					if errors.Is(err, sggov.ErrNotFound) {
						break // not published yet
					}
					return total, err
				}
			}
			n, err := SyncOfficial(ctx, q, staticSource(cached), co.ID, y)
			if err != nil {
				return total, err
			}
			total += n
		}
	}
	return total, nil
}

type staticSource []sggov.Holiday

func (s staticSource) Holidays(context.Context, int) ([]sggov.Holiday, error) { return s, nil }
