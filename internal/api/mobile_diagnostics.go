package api

import (
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mc373906408/codex-mobile-bridge-server/internal/security"
)

type diagnosticEvent struct {
	Time    int64  `json:"timeMs"`
	Elapsed int64  `json:"elapsedMs"`
	Layer   string `json:"layer"`
	Stage   string `json:"stage"`
	State   string `json:"state"`
}

type mobileReport struct {
	Format    string            `json:"format"`
	Version   string            `json:"appVersion"`
	Build     string            `json:"build"`
	OS        string            `json:"iosVersion"`
	Generated int64             `json:"generatedAtMs"`
	Events    []diagnosticEvent `json:"events"`
}

var diagnosticVersion = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){0,3}$`)
var diagnosticStages = map[string][]string{
	"ios": strings.Fields(`app.lifecycle network.path network.type network.ip network.dns network.reset web.document
		notification.tap notice.inbox notice.post native.open native.close native.notificationSources native.devices native.account native.uploadDiagnostics`),
	"web": {"web.auth"},
	"rust": strings.Fields(`network.reset api.transport api.bindings api.other business.connect business.authorize business.session
		notice.read notice.snapshot notice.subscribe workbench.auth vnt.settings vnt.local vnt.stream vnt.dns vnt.tcp vnt.tls vnt.wss
		vnt.registration vnt.server vnt.quic vnt.service vnt.candidate`),
}
var diagnosticStates = strings.Fields(`start end success failed timeout cancelled offline rejected retry preview invalid identity_changed
	http_2xx http_401 http_402 http_403 http_429 http_503 http_5xx http_other network relay tls view_denied forward backoff
	connected disconnected websocket confirmed empty refused unreachable configuration foreground background initial changed unchanged
	wifi cellular wired other unavailable dual ipv4 ipv6 none available dispatch loaded open received shown queued`)

func (report mobileReport) valid() bool {
	if report.Format != "codex-ios-cloud-diagnostics-v1" || !diagnosticVersion.MatchString(report.Version) ||
		!diagnosticVersion.MatchString(report.OS) || !diagnosticVersion.MatchString(report.Build) ||
		report.Generated <= 0 || len(report.Events) == 0 || len(report.Events) > 768 {
		return false
	}
	for _, e := range report.Events {
		if e.Time <= 0 || e.Elapsed < 0 || e.Elapsed > 86400000 ||
			!slices.Contains(diagnosticStages[e.Layer], e.Stage) || !slices.Contains(diagnosticStates, e.State) {
			return false
		}
	}
	return true
}

func (a *Server) mobileDiagnostics(w http.ResponseWriter, r *http.Request) error {
	device, _, err := a.device(r, "mobile", false)
	if err != nil {
		return err
	}
	if err = a.limit(r, "mobile_diagnostics", device.ID, 6, 10*time.Minute); err != nil {
		return err
	}
	var report mobileReport
	if err = bodyLimit(w, r, &report, 128*1024); err != nil {
		return err
	}
	if !report.valid() {
		return bad("invalid_diagnostics")
	}
	id, err := security.Random(8)
	if err != nil {
		return err
	}
	receipt := hex.EncodeToString(id)
	// Keep each line below Docker's partial-line boundary. Only re-encode
	// typed, validated data. The existing collector owns retention and rotation.
	requestID := a.transportRequestID(r)
	const size = 64
	count := (len(report.Events) + size - 1) / size
	for part := 0; part < count; part++ {
		chunk := report
		chunk.Events = report.Events[part*size : min((part+1)*size, len(report.Events))]
		data, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		log.Printf("mobile_diagnostics receipt=%s request_id=%s part=%d/%d report=%s", receipt, requestID, part+1, count, data)
	}
	writeJSON(w, http.StatusOK, map[string]string{"receipt": receipt})
	return nil
}
