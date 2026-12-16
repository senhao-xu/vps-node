package agentclient

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"vps-node/internal/agentupdate"
)

func TestUpdateClient(tester *testing.T) {
	const taskID = "0123456789abcdeffedcba9876543210"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer test-token" {
			tester.Error("missing authentication")
		}
		switch request.URL.Path {
		case "/api/agent/heartbeat":
			var payload HeartbeatRequest
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload.UpdateArch != "arm64" || payload.UpdateStatus == nil || payload.UpdateStatus.TaskID != taskID {
				tester.Errorf("unexpected update status %+v", payload)
			}
			io.WriteString(writer, `{"ok":true,"update":{"task_id":"`+taskID+`","manifest":{"version":"v2.0.0"}}}`)
		case "/api/agent/update/" + taskID:
			if request.Header.Get("Accept-Encoding") != "identity" || request.Method != http.MethodGet {
				tester.Error("expected unmodified GET")
			}
			switch requests.Add(1) {
			case 1:
				io.WriteString(writer, "fixture")
			case 2:
				http.Redirect(writer, request, "/wrong", http.StatusFound)
			case 3:
				writer.Header().Set("Content-Encoding", "gzip")
			case 4:
				writer.WriteHeader(http.StatusForbidden)
			}
		default:
			tester.Errorf("unexpected URL %s", request.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		tester.Fatal(err)
	}
	client.SetKey("test-token")
	heartbeat, err := client.Heartbeat(tester.Context(), HeartbeatRequest{UpdateArch: "arm64", UpdateStatus: &agentupdate.Status{TaskID: taskID, State: "failed"}})
	if err != nil || heartbeat.Update == nil || heartbeat.Update.Manifest.Version != "v2.0.0" {
		tester.Fatalf("unexpected command %+v, error=%v", heartbeat, err)
	}
	stream, err := client.DownloadUpdate(tester.Context(), taskID)
	if err != nil {
		tester.Fatal(err)
	}
	data, err := io.ReadAll(stream)
	stream.Close()
	if err != nil || string(data) != "fixture" {
		tester.Fatalf("download: %q %v", data, err)
	}
	for _, invalid := range []string{taskID, taskID, taskID, "../config", "", taskID + "a"} {
		if _, err := client.DownloadUpdate(tester.Context(), invalid); err == nil {
			tester.Fatal("invalid download accepted")
		}
	}
	if requests.Load() != 4 {
		tester.Errorf("unexpected downloads: %d", requests.Load())
	}
}
