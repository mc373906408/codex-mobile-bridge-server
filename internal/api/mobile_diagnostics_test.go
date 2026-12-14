package api

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/testutil"
)

func validMobileReport() mobileReport {
	return mobileReport{
		Format: "codex-ios-cloud-diagnostics-v1", Version: "2.2.3", Build: "146", OS: "18.2",
		Generated: time.Now().UnixMilli(),
		Events: []diagnosticEvent{
			{Time: time.Now().UnixMilli(), Stage: "native.open", State: "success", Layer: "ios"},
			{Time: time.Now().UnixMilli(), Stage: "vnt.candidate", State: "ipv4", Layer: "rust"},
			{Time: time.Now().UnixMilli(), Stage: "web.auth", State: "timeout", Layer: "web"},
		},
	}
}

func TestMobileDiagnosticsRequireMobileAuthorityAndReturnReceipt(t *testing.T) {
	s := testutil.Database(t)
	gateway, phone, _ := testutil.Devices(t, s)
	a, err := New(testutil.Config(), s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Hub.Shutdown)
	route := "/v1/mobile/diagnostics"
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	expectStatus(t, webRequest(t, a, http.MethodPost, route, validMobileReport(), nil), http.StatusUnauthorized, "authentication_required")
	expectStatus(t, webRequest(t, a, http.MethodPost, route, validMobileReport(), map[string]string{"Authorization": "Bearer " + gateway.Token}), http.StatusForbidden, "access_denied")
	headers := map[string]string{"Authorization": "Bearer " + phone.Token}
	bad := validMobileReport()
	bad.Events[0].Stage = "chat body"
	expectStatus(t, webRequest(t, a, http.MethodPost, route, bad, headers), http.StatusBadRequest, "invalid_diagnostics")
	expectStatus(t, webRequest(t, a, http.MethodPost, route, map[string]string{"chat": "private content"}, headers), http.StatusBadRequest, "invalid_body")
	expectStatus(t, webRequest(t, a, http.MethodPost, route, map[string]string{"format": strings.Repeat("x", 128*1024)}, headers), http.StatusBadRequest, "invalid_body")
	if strings.Contains(logs.String(), "mobile_diagnostics receipt=") {
		t.Fatal("rejected upload was logged as a report")
	}
	report := validMobileReport()
	for len(report.Events) < 768 {
		report.Events = append(report.Events, diagnosticEvent{Time: report.Generated, Elapsed: int64(len(report.Events)), Layer: "ios", Stage: "native.notificationSources", State: "queued"})
	}
	w := webRequest(t, a, http.MethodPost, route, report, headers)
	expectStatus(t, w, http.StatusOK, "")
	var receipt struct {
		Receipt string `json:"receipt"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || len(receipt.Receipt) != 16 {
		t.Fatal("successful upload did not return a diagnostic receipt", err)
	}
	if _, err := hex.DecodeString(receipt.Receipt); err != nil {
		t.Fatal("malformed diagnostic ID")
	}
	var restored []diagnosticEvent
	for _, line := range strings.Split(logs.String(), "\n") {
		if !strings.Contains(line, "mobile_diagnostics receipt="+receipt.Receipt+" ") {
			continue
		}
		_, body, ok := strings.Cut(line, fmt.Sprintf(" part=%d/12 report=", len(restored)/64+1))
		var chunk mobileReport
		if !ok || len(line) >= 16*1024 || json.Unmarshal([]byte(body), &chunk) != nil || !chunk.valid() || len(chunk.Events) != 64 || chunk.Generated != report.Generated {
			t.Fatal("could not recover a complete, ordered report chunk")
		}
		restored = append(restored, chunk.Events...)
	}
	if !slices.Equal(report.Events, restored) {
		t.Fatal("missing or reordered diagnostic events")
	}
	for _, secret := range []string{phone.Token, gateway.Token, "chat body", "private content"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("sensitive value in application log")
		}
	}
	for i := 0; i < 2; i++ {
		expectStatus(t, webRequest(t, a, http.MethodPost, route, validMobileReport(), headers), http.StatusOK, "")
	}
	expectStatus(t, webRequest(t, a, http.MethodPost, route, validMobileReport(), headers), http.StatusTooManyRequests, "rate_limited")
}

func TestMobileDiagnosticReportAllowsKnownStagesAndRejectsPrivatePayloads(t *testing.T) {
	report := validMobileReport()
	if !report.valid() {
		t.Fatal("valid iOS connection stages were rejected")
	}
	for _, mutate := range []func(*mobileReport){
		func(r *mobileReport) { r.Events = nil },
		func(r *mobileReport) { r.Generated = 0 },
		func(r *mobileReport) { r.Events[1].State = "203.0.113.8" },
		func(r *mobileReport) { r.Events[1].Stage = "https://user:password@gateway/?token=secret" },
		func(r *mobileReport) { r.Events[2].Layer = "rust" },
		func(r *mobileReport) { r.Version = "2.2.3 token=secret" },
		func(r *mobileReport) { r.Events[0].Elapsed = 86400001 },
	} {
		invalid := validMobileReport()
		mutate(&invalid)
		if invalid.valid() {
			t.Fatal("private or unbounded diagnostic was accepted")
		}
	}
	tooMany := validMobileReport()
	tooMany.Events = make([]diagnosticEvent, 769)
	if tooMany.valid() {
		t.Fatal("oversized diagnostic report was accepted")
	}
	encoded, err := json.Marshal(report)
	if err != nil || len(encoded) > 128*1024 {
		t.Fatal("valid diagnostic report cannot fit the request limit", err)
	}
}
