// Package sggov wraps Singapore government open-data APIs (data.gov.sg):
// UEN / ACRA entity lookup and MOM's public holiday list. They need no key;
// anonymous calls are rate-limited, so callers should cache and run them
// rarely (on save, or once a day).
package sggov

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Client calls data.gov.sg.
type Client struct {
	HTTP    *http.Client
	Base    string // https://data.gov.sg (datastore API)
	APIBase string // https://api-production.data.gov.sg (collections metadata)
	// Anonymous calls are rate-limited: on HTTP 429 wait and retry.
	Retries int
	Backoff time.Duration
}

// New returns a client for the public endpoints.
func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 20 * time.Second}, Base: "https://data.gov.sg", APIBase: "https://api-production.data.gov.sg",
		Retries: 4, Backoff: 5 * time.Second}
}

// Dataset and collection IDs on data.gov.sg.
const (
	uenCollection     = "1"   // Registered Entities with Unique Entity Number
	holidayCollection = "691" // Singapore Public Holidays (MOM)
)

// ErrNotFound means no record matched.
var ErrNotFound = errors.New("not found")

func (c *Client) getJSON(ctx context.Context, u string, out any) error {
	for attempt := 0; ; attempt++ {
		err := c.getOnce(ctx, u, out)
		if !errors.Is(err, errRateLimited) || attempt >= c.Retries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.Backoff * time.Duration(attempt+1)):
		}
	}
}

var errRateLimited = errors.New("data.gov.sg is rate-limiting requests — try again in a minute")

func (c *Client) getOnce(ctx context.Context, u string, out any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("data.gov.sg: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return errRateLimited
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("data.gov.sg returned %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func (c *Client) childDatasets(ctx context.Context, collection string) ([]string, error) {
	var meta struct {
		Data struct {
			CollectionMetadata struct {
				ChildDatasets []string `json:"childDatasets"`
			} `json:"collectionMetadata"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, c.APIBase+"/v2/public/api/collections/"+collection+"/metadata", &meta); err != nil {
		return nil, err
	}
	return meta.Data.CollectionMetadata.ChildDatasets, nil
}

func (c *Client) search(ctx context.Context, dataset string, params url.Values, out any) (int, error) {
	params.Set("resource_id", dataset)
	var res struct {
		Success bool `json:"success"`
		Result  struct {
			Records json.RawMessage `json:"records"`
			Total   int             `json:"total"`
		} `json:"result"`
	}
	if err := c.getJSON(ctx, c.Base+"/api/action/datastore_search?"+params.Encode(), &res); err != nil {
		return 0, err
	}
	if !res.Success {
		return 0, errors.New("data.gov.sg search failed")
	}
	return res.Result.Total, json.Unmarshal(res.Result.Records, out)
}

// Entity is a registered entity from the UEN dataset.
type Entity struct {
	UEN        string `json:"uen"`
	Name       string `json:"entity_name"`
	Type       string `json:"entity_type_desc"`
	Status     string `json:"uen_status_desc"`
	Agency     string `json:"issuance_agency_desc"`
	IssueDate  string `json:"uen_issue_date"`
	Street     string `json:"reg_street_name"`
	PostalCode string `json:"reg_postal_code"`
}

// Registered reports whether the UEN is live.
func (e *Entity) Registered() bool { return strings.EqualFold(e.Status, "Registered") }

// LookupUEN finds an entity by UEN (ACRA and the other UEN issuance agencies).
func (c *Client) LookupUEN(ctx context.Context, uen string) (*Entity, error) {
	uen = strings.ToUpper(strings.TrimSpace(uen))
	if uen == "" {
		return nil, ErrNotFound
	}
	sets, err := c.childDatasets(ctx, uenCollection)
	if err != nil {
		return nil, err
	}
	f, _ := json.Marshal(map[string]string{"uen": uen})
	for _, ds := range sets {
		var recs []Entity
		if _, err := c.search(ctx, ds, url.Values{"filters": {string(f)}, "limit": {"5"}}, &recs); err != nil {
			return nil, err
		}
		for _, r := range recs {
			if strings.EqualFold(r.UEN, uen) {
				return &r, nil
			}
		}
	}
	return nil, ErrNotFound
}

// Holiday is one gazetted public holiday ("… (Observed)" = the day in lieu).
type Holiday struct {
	Date time.Time
	Name string
}

// Holidays returns MOM's public holidays for a year, or ErrNotFound if the
// year has not been published yet (MOM publishes about a year ahead).
func (c *Client) Holidays(ctx context.Context, year int) ([]Holiday, error) {
	sets, err := c.childDatasets(ctx, holidayCollection)
	if err != nil {
		return nil, err
	}
	// The collection has one dataset per year plus a combined one; use the
	// dataset with the most entries for the year.
	prefix := fmt.Sprintf("%04d-", year)
	var best []Holiday
	for _, ds := range sets {
		var recs []struct {
			Date    string `json:"date"`
			Holiday string `json:"holiday"`
		}
		if _, err := c.search(ctx, ds, url.Values{"limit": {"1000"}}, &recs); err != nil {
			return nil, err
		}
		var out []Holiday
		for _, r := range recs {
			if !strings.HasPrefix(r.Date, prefix) {
				continue
			}
			d, err := time.Parse("2006-01-02", r.Date)
			if err != nil {
				continue
			}
			name := strings.ReplaceAll(strings.TrimSpace(r.Holiday), "’", "'")
			out = append(out, Holiday{Date: d, Name: strings.Replace(name, "(Observed)", "(in lieu)", 1)})
		}
		if len(out) > len(best) {
			best = out
		}
	}
	if len(best) == 0 {
		return nil, ErrNotFound
	}
	sort.Slice(best, func(i, j int) bool { return best[i].Date.Before(best[j].Date) })
	return best, nil
}
