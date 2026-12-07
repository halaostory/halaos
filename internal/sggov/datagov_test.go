package sggov

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fake(t *testing.T) *Client {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/public/api/collections/1/metadata", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"collectionMetadata":{"childDatasets":["d_a","d_b"]}}}`))
	})
	mux.HandleFunc("/v2/public/api/collections/691/metadata", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"collectionMetadata":{"childDatasets":["d_all","d_2025","d_2026"]}}}`))
	})
	calls := 0
	mux.HandleFunc("/api/action/datastore_search", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 { // first call is rate-limited; the client retries
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		q := r.URL.Query()
		switch q.Get("resource_id") {
		case "d_a":
			_, _ = w.Write([]byte(`{"success":true,"result":{"records":[],"total":0}}`))
		case "d_b":
			if !strings.Contains(q.Get("filters"), `"uen":"199802418D"`) {
				_, _ = w.Write([]byte(`{"success":true,"result":{"records":[],"total":0}}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":{"records":[{"uen":"199802418D","issuance_agency_desc":"ACRA","uen_status_desc":"Registered","entity_name":"SEMBCORP INDUSTRIES LTD","entity_type_desc":"Local Company","reg_street_name":"HILL STREET","reg_postal_code":"179360"}],"total":1}}`))
		case "d_all": // the combined dataset may hold only part of a year
			_, _ = w.Write([]byte(`{"success":true,"result":{"records":[{"date":"2026-01-01","holiday":"New Year’s Day"}],"total":1}}`))
		case "d_2025":
			_, _ = w.Write([]byte(`{"success":true,"result":{"records":[{"date":"2025-01-01","holiday":"New Year’s Day"}],"total":1}}`))
		case "d_2026":
			_, _ = w.Write([]byte(`{"success":true,"result":{"records":[{"date":"2026-08-10","holiday":"National Day (Observed)"},{"date":"2026-01-01","holiday":"New Year’s Day"}],"total":2}}`))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := New()
	c.Base, c.APIBase, c.Backoff = srv.URL, srv.URL, time.Millisecond
	return c
}

func TestLookupUEN(t *testing.T) {
	c := fake(t)
	e, err := c.LookupUEN(context.Background(), " 199802418d ")
	if err != nil || e.Name != "SEMBCORP INDUSTRIES LTD" || !e.Registered() || e.PostalCode != "179360" {
		t.Fatalf("%v %+v", err, e)
	}
	if _, err := c.LookupUEN(context.Background(), "200000000Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestHolidays(t *testing.T) {
	c := fake(t)
	hs, err := c.Holidays(context.Background(), 2026)
	if err != nil || len(hs) != 2 || hs[0].Name != "New Year's Day" || hs[1].Name != "National Day (in lieu)" {
		t.Fatalf("%v %+v", err, hs)
	}
	if _, err := c.Holidays(context.Background(), 2030); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
}
