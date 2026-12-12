package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/agentskills"
	"github.com/QuantumNous/astrlink/core/internal/acprelay"
)

func TestRemoteACPConsoleBoundary(t *testing.T) {
	c := newFixture(t, testPassword).console
	hub, err := acprelay.OpenHub(t.Context(), t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	c.acp = hub
	post := call{method: "POST", path: acprelay.RemotePath, body: `{"action":"worker","name":"dev"}`, page: true}
	if got := post.do(c).Code; got != 401 {
		t.Fatalf("unauthenticated creation: %d", got)
	}
	post.cookie = sessionFrom(t, login(c, testPassword))
	post.page = false
	if got := post.do(c).Code; got != 403 {
		t.Fatalf("missing console header: %d", got)
	}
	post.page = true
	result := post.do(c)
	if result.Code != 200 || !strings.Contains(result.Body.String(), "acpw_") {
		t.Fatalf("creation: %d", result.Code)
	}
	get := call{method: "GET", path: acprelay.RemotePath, cookie: post.cookie}
	result = get.do(c)
	if result.Code != 200 || !strings.Contains(result.Body.String(), `"name":"dev"`) || strings.Contains(result.Body.String(), "acpw_") {
		t.Fatal("bad status")
	}
	pending := get
	pending.path += "?view=pending"
	if brief := pending.do(c); brief.Code != 200 || strings.TrimSpace(brief.Body.String()) != `{"pending":0}` {
		t.Fatal("badge should contain only the pending count")
	}
	get.path += "/client"
	if get.do(c).Code != http.StatusUnauthorized {
		t.Fatal("session is not an ACP token")
	}
	if dl := (call{method: "GET", path: agentskills.DownloadPath}).do(c); dl.Code != 200 || dl.Header().Get("Content-Type") != "application/zip" {
		t.Fatal("missing portable skill download")
	}
}
