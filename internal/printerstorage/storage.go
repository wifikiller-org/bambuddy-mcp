// Package printerstorage inspects external printer storage through BamBuddy.
// It deliberately has no write transport: the upstream API cannot prove safe deletion.
package printerstorage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/wifikiller-org/bambuddy-mcp/internal/bambuddy"
)

type Reader interface {
	DecodeJSON(context.Context, string, string, any, any) error
}

type Error struct {
	Code       string `json:"code"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

func (e *Error) Error() string {
	if e.HTTPStatus != 0 {
		return fmt.Sprintf("printer storage: %s (HTTP %d)", e.Code, e.HTTPStatus)
	}
	return "printer storage: " + e.Code
}

type Service struct {
	reader Reader
	now    func() time.Time
	mu     sync.Mutex
	plans  map[string]*storedPlan
}

func New(reader Reader) *Service {
	return &Service{reader: reader, now: time.Now, plans: make(map[string]*storedPlan)}
}

func (s *Service) get(ctx context.Context, endpoint string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	err := s.reader.DecodeJSON(ctx, http.MethodGet, endpoint, nil, out)
	if err == nil {
		return nil
	}
	var response *bambuddy.HTTPError
	if errors.As(err, &response) {
		code := "upstream_http_error"
		switch response.Status {
		case 401, 403:
			code = "permission_denied"
		case 404, 405, 501:
			code = "endpoint_unavailable"
		}
		return &Error{Code: code, HTTPStatus: response.Status}
	}
	if ctx.Err() != nil {
		return &Error{Code: "query_cancelled_or_timed_out"}
	}
	// Never expose upstream bodies, transport URLs or parser errors containing credentials.
	return &Error{Code: "upstream_transport_or_response_error"}
}

type Printer struct {
	ID                    int     `json:"printer_id"`
	Model                 *string `json:"printer_model"`
	Connected             bool    `json:"connected"`
	State                 *string `json:"reported_state"`
	SDCardReported        *bool   `json:"sd_card_reported_present"`
	StatusFreshness       string  `json:"status_freshness"`
	ActivePendingJobScope string  `json:"active_pending_job_scope"`
}

func (s *Service) printer(ctx context.Context, id int) (Printer, error) {
	out := Printer{ID: id, StatusFreshness: "unverified", ActivePendingJobScope: "unverified"}
	if id < 1 || id > 2147483647 {
		return out, &Error{Code: "invalid_printer_id"}
	}
	var identity struct {
		ID    int     `json:"id"`
		Model *string `json:"model"`
	}
	if err := s.get(ctx, fmt.Sprintf("/printers/%d", id), &identity); err != nil {
		return out, err
	}
	if identity.ID != id {
		return out, &Error{Code: "printer_identity_mismatch"}
	}
	var status struct {
		ID        int     `json:"id"`
		Connected *bool   `json:"connected"`
		State     *string `json:"state"`
		SDCard    *bool   `json:"sdcard"`
	}
	if err := s.get(ctx, fmt.Sprintf("/printers/%d/status", id), &status); err != nil {
		return out, err
	}
	if status.ID != id || status.Connected == nil {
		return out, &Error{Code: "invalid_printer_status"}
	}
	out.Model, out.Connected = identity.Model, *status.Connected
	if out.Connected {
		out.State, out.SDCardReported = status.State, status.SDCard
	}
	return out, nil
}

func limitations() []string {
	return []string{
		"External FTPS-visible storage only; not internal eMMC or a complete filesystem view.",
		"Printer status is cached; observation time is not telemetry freshness. SD presence may be a schema default.",
		"Listing categories are path/extension hints, not proof of origin, ownership or job associations.",
		"FTP LIST timestamps have unverified timezone, precision and inferred year; none authorize deletion.",
		"Active/pending job coverage and an atomic printer-side cleanup guard are unavailable.",
		"Cleanup execution is unsupported for every model and firmware; all files remain protected.",
	}
}

type Info struct {
	Printer
	QueriedAt               time.Time `json:"queried_at"`
	Source                  string    `json:"source"`
	SDCardAvailable         *bool     `json:"sd_card_available"`
	TotalBytes              *int64    `json:"total_bytes"`
	UsedBytes               *int64    `json:"used_bytes"`
	FreeBytes               *int64    `json:"free_bytes"`
	UtilizationPercent      *float64  `json:"utilization_percent"`
	UpstreamListedFileBytes *int64    `json:"upstream_listed_file_bytes"`
	CapacityState           string    `json:"capacity_state"`
	Limitations             []string  `json:"limitations"`
}

func (s *Service) Storage(ctx context.Context, id int) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	out := Info{Source: "BamBuddy printer storage API / FTPS", CapacityState: "unavailable", Limitations: limitations()}
	p, err := s.printer(ctx, id)
	if err != nil {
		return out, err
	}
	out.Printer, out.QueriedAt = p, s.now().UTC()
	out.Limitations = append(out.Limitations,
		"total_bytes, used_bytes and utilization are unavailable; upstream used_bytes sums selected directory entries, not filesystem allocation.",
		"free_bytes, when returned, is BamBuddy's parsed AVBL reply; support is not guaranteed on A1. STAT is not parsed.")
	if !p.Connected {
		out.Limitations = append(out.Limitations, "Printer offline; no FTPS query attempted.")
		return out, nil
	}
	if p.SDCardReported != nil && !*p.SDCardReported {
		out.Limitations = append(out.Limitations, "No SD card reported; no FTPS query attempted. This is not fresh absence evidence.")
		return out, nil
	}
	var raw struct {
		Used *int64 `json:"used_bytes"`
		Free *int64 `json:"free_bytes"`
	}
	if err := s.get(ctx, fmt.Sprintf("/printers/%d/storage", id), &raw); err != nil {
		return out, err
	}
	if (raw.Used != nil && *raw.Used < 0) || (raw.Free != nil && *raw.Free < 0) {
		return out, &Error{Code: "invalid_storage_response"}
	}
	out.UpstreamListedFileBytes, out.FreeBytes = raw.Used, raw.Free
	if raw.Free != nil {
		out.CapacityState = "free_bytes_only"
	}
	out.QueriedAt = s.now().UTC()
	return out, nil
}
