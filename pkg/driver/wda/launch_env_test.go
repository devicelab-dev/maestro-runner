package wda

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// The run's launch environment goes with the session's own launch of the app
// and with every launch after it, under the launch's own variables.
func TestLaunchEnvGoesWithEveryLaunch(t *testing.T) {
	type env = map[string]string
	var session, launch env
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/wda/apps/launch"):
			var body struct{ Environment env }
			_ = json.NewDecoder(r.Body).Decode(&body)
			launch = body.Environment
		case r.URL.Path == "/session":
			var body struct {
				Capabilities struct {
					AlwaysMatch struct{ Environment env }
				}
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			session = body.Capabilities.AlwaysMatch.Environment
		}
		jsonResponse(w, map[string]interface{}{"value": map[string]interface{}{"sessionId": "s1"}})
	}))
	defer server.Close()
	client := createTestDriver(server).client

	run := func(own env) {
		t.Helper()
		session, launch = nil, nil
		if err := client.CreateSession("com.example.app", ""); err != nil {
			t.Fatal(err)
		}
		if err := client.LaunchAppWithArgs("com.example.app", nil, own); err != nil {
			t.Fatal(err)
		}
	}

	run(nil)
	if session != nil || launch != nil {
		t.Errorf("without the flag: session %v, launch %v, want no environment", session, launch)
	}

	client.SetLaunchEnv(env{"LIB": "run", "MODE": "run"})
	run(env{"MODE": "flow"})
	if want := (env{"LIB": "run", "MODE": "run"}); !reflect.DeepEqual(session, want) {
		t.Errorf("session launch: %v, want %v", session, want)
	}
	if want := (env{"LIB": "run", "MODE": "flow"}); !reflect.DeepEqual(launch, want) {
		t.Errorf("launch: %v, want %v", launch, want)
	}
	if want := (env{"LIB": "run", "MODE": "run"}); !reflect.DeepEqual(client.launchEnv, want) {
		t.Errorf("the run's own environment changed to %v", client.launchEnv)
	}
}
