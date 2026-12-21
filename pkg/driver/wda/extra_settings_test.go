package wda

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// The run's own settings reach WebDriverAgent with every session, and keep
// their value when the driver sends the same setting later.
func TestExtraSettingsKeepTheirValue(t *testing.T) {
	applied := map[string]interface{}{} // what WebDriverAgent holds
	refuse := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/appium/settings") {
			var body struct{ Settings map[string]interface{} }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, ours := body.Settings["respectSystemAlerts"]; ours && refuse {
				w.WriteHeader(http.StatusBadRequest)
				jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"error": "invalid argument", "message": "no such setting"}})
				return
			}
			for k, v := range body.Settings {
				applied[k] = v
			}
		}
		jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"sessionId": "s1"}})
	}))
	defer server.Close()
	d := createTestDriver(server)
	d.client.SetExtraSettings(map[string]interface{}{"respectSystemAlerts": true, "waitForIdleTimeout": 2})

	d.client.sessionID = ""
	if err := d.EnsureSession("com.example.app"); err != nil {
		t.Fatal(err)
	}
	if applied["respectSystemAlerts"] != true || applied["waitForIdleTimeout"] != 2.0 {
		t.Errorf("WebDriverAgent holds %v, want the run's own values", applied)
	}
	if applied["shouldWaitForQuiescence"] != false || applied["snapshotMaxDepth"] != 62.0 {
		t.Errorf("WebDriverAgent holds %v, want the driver's other settings as before", applied)
	}

	refuse = true
	d.client.sessionID = ""
	if err := d.EnsureSession("com.example.app"); err == nil || !strings.Contains(err.Error(), "--wda-setting") {
		t.Errorf("error = %v, want one that names --wda-setting", err)
	}
	if d.client.HasSession() {
		t.Error("the session is still open, so the next launchApp would run without the setting")
	}
	if res := d.launchApp(&flow.LaunchAppStep{AppID: "com.example.app"}); res.Success {
		t.Error("launchApp passed without the setting")
	}
}
