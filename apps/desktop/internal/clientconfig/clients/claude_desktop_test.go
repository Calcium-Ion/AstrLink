package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
)

func TestClaudeDesktopSelectsItsOwnProfileAndRestoresExistingSetup(t *testing.T) {
	home := scratchHome(t)
	if ClaudeDesktop.Detected(home, "") {
		t.Fatal("mistook Claude Code for Claude Desktop")
	}
	paths := ClaudeDesktop.ConfigPaths(home, "", nil)
	for _, path := range paths {
		if !strings.HasPrefix(path, home.Dir()+string(filepath.Separator)) {
			t.Fatalf("path outside scratch home: %s", path)
		}
	}
	const standard = `{"deploymentMode":"1p","mcpServers":{"work":{"args":["private-argument"]}}}`
	writeFile(t, paths[3], standard)
	if !ClaudeDesktop.Detected(home, "") {
		t.Fatal("did not detect a first-party install")
	}
	const index = `{"appliedId":"work","entries":[{"id":"work","name":"Work","extra":1}],"version":2}`
	const prefs = `{"preferences":{"theme":"dark"}}`
	writeFile(t, paths[1], index)
	writeFile(t, paths[2], prefs)
	other := filepath.Join(filepath.Dir(paths[0]), "work.json")
	writeFile(t, other, `{"inferenceGatewayApiKey":"other-secret"}`)
	cli := Claude.ConfigPaths(home, "", nil)[0]
	writeFile(t, cli, `{"model":"unchanged"}`)
	selection, err := cc.Select(&cc.Models{Model: some("claude-sonnet-5"), Models: []string{"claude-opus-5", "claude-sonnet-5"}}, ClaudeDesktop)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := cc.PreviewPlace(home, place(ClaudeDesktop), origin, &cc.PreviewWrite{
		Selection: selection, Secret: cc.Secret{ID: "token_01", Token: token}, Hint: cc.TokenHint(token),
	})
	if err != nil || len(preview.Files) != 4 || preview.Replaced != 2 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	raw, err := json.Marshal(preview)
	if err != nil || strings.Contains(string(raw), token) || strings.Contains(string(raw), "private-argument") || strings.Contains(string(raw), "other-secret") {
		t.Fatal("unexpected data in preview")
	}
	chosen := selection.Connection("", "token_01", token, origin)
	asked := writeAt(t, home, ClaudeDesktop, chosen, false)
	if asked == nil || readJSON(t, paths[0]) != nil {
		t.Fatal("switched active profiles without confirmation")
	}
	sameStrings(t, askedKeys(asked), "appliedId", "Claude.deploymentMode")
	writeAt(t, home, ClaudeDesktop, chosen, true)
	if runtime.GOOS != "windows" && fileMode(t, paths[0]) != 0o600 {
		t.Fatal("gateway profile should be owner-only")
	}
	profile, _ := readFile(t, paths[0])
	sameJSON(t, profile, `{
		"inferenceProvider":"gateway", "inferenceGatewayBaseUrl":"`+origin+`",
		"inferenceGatewayApiKey":"`+token+`", "inferenceGatewayAuthScheme":"bearer",
		"inferenceCredentialKind":"static", "inferenceModels":["claude-sonnet-5","claude-opus-5"]
	}`)
	meta, _ := readFile(t, paths[1])
	sameJSON(t, meta, `{"appliedId":"`+desktopProfileID+`","entries":[{"id":"work","name":"Work","extra":1},{"id":"`+desktopProfileID+`","name":"AstrLink"}],"version":2}`)
	for _, path := range paths[2:] {
		if got := at(readJSON(t, path), "deploymentMode"); got != "3p" {
			t.Fatalf("mode at %s: %v", path, got)
		}
	}
	status := statusOf(t, home, ClaudeDesktop, origin)
	if status.State != cc.Configured || *status.Models.Model != "claude-sonnet-5" {
		t.Fatalf("status: %+v", status)
	}
	sameStrings(t, status.Models.Models, "claude-sonnet-5", "claude-opus-5")
	if asked := writeAt(t, home, ClaudeDesktop, chosen, false); asked != nil {
		t.Fatalf("repeat: %+v", asked)
	}
	removeAt(t, home, ClaudeDesktop)
	if readJSON(t, paths[0]) != nil {
		t.Fatal("profile left behind")
	}
	for path, want := range map[string]string{paths[1]: index, paths[2]: prefs, paths[3]: standard, other: `{"inferenceGatewayApiKey":"other-secret"}`, cli: `{"model":"unchanged"}`} {
		if got := readJSON(t, path); !reflect.DeepEqual(got, decode(t, want)) {
			t.Fatalf("%s: %+v", path, got)
		}
	}
}

func TestClaudeDesktopSealedTokenSurvivesSyncAndRewrites(t *testing.T) {
	home := scratchHome(t)
	mkdir(t, ClaudeDesktop.Dir(home, ""))
	paths := ClaudeDesktop.ConfigPaths(home, "", nil)
	if asked := writeAt(t, home, ClaudeDesktop, connection(nil), false); asked != nil {
		t.Fatal(asked)
	}
	profile, _ := readFile(t, paths[0])
	if strings.Contains(profile, desktopModels) {
		t.Fatal("empty selection should use discovery")
	}
	const sealed = "__sealed__:v1:opaque"
	writeFile(t, paths[0], strings.ReplaceAll(profile, token, sealed))
	if status := statusOf(t, home, ClaudeDesktop, origin); status.State != cc.Configured {
		t.Fatal(status.State)
	}
	const moved = "http://localhost:9000"
	syncAt(t, home, moved)
	chosen := connection(models("model", "claude-opus-5"))
	chosen.Origin = moved
	if asked := writeAt(t, home, ClaudeDesktop, chosen, false); asked != nil {
		t.Fatal(asked)
	}
	if got := readJSON(t, paths[0]); at(got, desktopURL) != moved || at(got, desktopKey) != sealed {
		t.Fatal("port sync or model edit replaced a sealed key")
	}
	chosen.Token = otherToken
	writeAt(t, home, ClaudeDesktop, chosen, true)
	if got := at(readJSON(t, paths[0]), desktopKey); got != otherToken {
		t.Fatal("token rotation did not replace a sealed key")
	}
	records, _ := readFile(t, cc.RecordsPath(home))
	if strings.Contains(records, otherToken) || strings.Contains(records, sealed) {
		t.Fatal("saved a credential in the record")
	}
	profile, _ = readFile(t, paths[0])
	writeFile(t, paths[0], strings.ReplaceAll(profile, otherToken, sealed))
	removeAt(t, home, ClaudeDesktop)
	for _, path := range paths {
		if _, exists := readFile(t, path); exists {
			t.Fatalf("created file left behind: %s", path)
		}
	}
}

func TestClaudeDesktopRemovesOnlyItsProfileAfterUserSwitches(t *testing.T) {
	const index = `{"entries":[{"id":"work","name":"Work"}],"appliedId":null}`
	first := planWrite(t, ClaudeDesktop, texts(missing, index, missing, `{"deploymentMode":"1p"}`), connection(nil), nil)
	files := texts(first.Contents...)
	// The app can clear an implicit mode without changing the active profile.
	*files[2] = `{}`
	if inspect(ClaudeDesktop, files, first.Record, origin) != cc.Configured {
		t.Fatal("an implicit third-party mode should still use the applied profile")
	}
	files = texts(first.Contents...)
	removals := planRemove(t, ClaudeDesktop, files, first.Record)
	sameJSON(t, removals[1].Contents, index)

	const switched = `{"entries":[{"id":"work","name":"Work"},{"id":"` + desktopProfileID + `","name":"AstrLink"}],"appliedId":"work"}`
	*files[1] = switched
	if inspect(ClaudeDesktop, files, first.Record, origin) != cc.Modified {
		t.Fatal("missed the switch")
	}
	removals = planRemove(t, ClaudeDesktop, files, first.Record)
	if removals[0] != deleted || removals[2] != unchanged || removals[3] != unchanged {
		t.Fatalf("unexpected profile or mode changes: %+v", removals)
	}
	sameJSON(t, removals[1].Contents, `{"entries":[{"id":"work","name":"Work"}],"appliedId":"work"}`)

	const empty = `{"entries":[],"appliedId":null}`
	first = planWrite(t, ClaudeDesktop, texts(missing, empty, missing, missing), connection(nil), nil)
	removals = planRemove(t, ClaudeDesktop, texts(first.Contents...), first.Record)
	sameJSON(t, removals[1].Contents, empty)
}

func TestClaudeDesktopRestoresAnExistingHTTPSGateway(t *testing.T) {
	const original = `{"inferenceGatewayBaseUrl":"https://work.example","inferenceGatewayApiKey":"existing","inferenceProvider":"gateway"}`
	plan := planWrite(t, ClaudeDesktop, texts(original, missing, missing, missing), connection(nil), nil)
	removals := planRemove(t, ClaudeDesktop, texts(plan.Contents...), plan.Record)
	sameJSON(t, removals[0].Contents, original)
}

func TestClaudeDesktopRejectsInvalidFilesRemoteHTTPAndLiveEdits(t *testing.T) {
	empty := texts(missing, missing, missing, missing)
	remote := connection(nil)
	remote.Origin = "http://192.168.1.1:18317"
	if _, err := cc.PlanWrite(ClaudeDesktop, empty, remote, nil, nil); err == nil {
		t.Fatal("accepted non-loopback HTTP")
	}
	for _, bad := range []string{"{bad", `{"entries":"broken"}`} {
		if _, err := cc.PlanWrite(ClaudeDesktop, texts(missing, bad, missing, missing), connection(nil), nil, nil); err == nil || err.File != 1 {
			t.Fatalf("invalid metadata: %+v", err)
		}
	}
	first := planWrite(t, ClaudeDesktop, empty, connection(nil), nil)
	if _, _, err := cc.PlanSync(ClaudeDesktop, texts(first.Contents...), first.Record, remote.Origin); err == nil {
		t.Fatal("synced non-loopback HTTP")
	}
	for i, change := range []struct{ from, to string }{{token, otherToken}, {desktopProfileID, "other"}, {"3p", "1p"}} {
		files := texts(first.Contents...)
		*files[i] = strings.ReplaceAll(*files[i], change.from, change.to)
		if inspect(ClaudeDesktop, files, first.Record, origin) != cc.Modified {
			t.Fatalf("failed to detect change in file %d", i)
		}
		if synced, _ := planSync(t, ClaudeDesktop, files, first.Record, "http://localhost:9000"); synced != nil {
			t.Fatal("synced a changed connection")
		}
	}
	home := scratchHome(t)
	dir := filepath.Dir(ClaudeDesktop.ConfigPaths(home, "", nil)[3])
	mkdir(t, dir)
	if runtime.GOOS == "windows" {
		writeFile(t, filepath.Join(dir, "lockfile"), "")
	} else if err := os.Symlink("host-"+strconv.Itoa(os.Getpid()), filepath.Join(dir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	if _, _, failed := cc.WriteWith(home, place(ClaudeDesktop), connection(nil), nil, tokens(), false); failed == nil || !strings.Contains(failed.Message, "is open") {
		t.Fatalf("did not wait for Desktop to quit: %v", failed)
	}
}
