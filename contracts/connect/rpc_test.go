package connect

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRPCSchemas(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef"
	pub := make([]byte, 1984)
	sum := sha256.Sum256(pub)
	device := hex.EncodeToString(sum[:])
	sig := Signature{1, SigAlgHybrid, device, make([]byte, 64), make([]byte, 3309)}
	member := Member{Name: "peer", DeviceID: device, Identity: pub, KEMAlg: KEMAlgHybrid, Encap: make([]byte, 1216), Role: Primary}
	manifest := Manifest{GroupID: id, Generation: 2, KeyGen: 2, SuiteVersion: 1, Previous: device, Members: []Member{member}, Revoked: []string{}, Signature: sig}
	header := SyncHeader{1, device, 1, 8, SyncEncodingGzip}
	pkg := SyncPackage{header, make([]byte, 28), sig}
	hello := SessionHelloRequest{1, 1, 1, 0, "linux", "amd64", "1", "stable", "manual_only", false, ""}
	status := UpdateStatusResponse{id, "pending"}
	for _, tc := range []struct {
		method   Method
		req, res any
	}{
		{SessionHello, hello, SessionHelloResponse(hello)}, {StatusGet, StatusGetRequest{}, StatusGetResponse(hello)},
		{GroupManifestSync, GroupManifestSyncRequest{1}, GroupManifestSyncResponse{1, 2, false, []Manifest{manifest}}}, {GroupRekey, GroupRekeyRequest{Manifest: manifest, Envelopes: []Envelope{{device, make([]byte, 1200)}}, Signature: sig}, GroupRekeyResponse{2}},
		{SyncHead, SyncHeadRequest{}, SyncHeadResponse{SyncHeader: header}},
		{SyncHead, SyncHeadRequest{Mailbox: MailboxStatus}, SyncHeadResponse{SyncHeader: header, BoxEnabled: true, BoxDigest: device}},
		{SyncHead, SyncHeadRequest{Mailbox: MailboxNotify}, SyncHeadResponse{SyncHeader: header, BoxEnabled: true}},
		{SyncPull, SyncPullRequest{1, 0}, SyncPullResponse(pkg)}, {SyncPush, SyncPushRequest(pkg), SyncPushResponse{1, 8}},
		{UpdatePlan, UpdatePlanRequest{Channel: "stable"}, UpdatePlanResponse{"v1", "manual_only"}}, {UpdateStart, UpdateStartRequest{id, "v1"}, UpdateStartResponse(status)},
		{UpdateStatus, UpdateStatusRequest{id}, status}, {UpdateCancel, UpdateCancelRequest{id}, UpdateCancelResponse(status)},
		{GroupLeave, GroupLeaveRequest{}, GroupLeaveResponse{}},
	} {
		for i, v := range []any{tc.req, tc.res} {
			body, err := CanonicalJSON(v)
			if err != nil {
				t.Fatal(err)
			}
			m := Message{1, tc.method, body}
			decode := m.DecodeRequest
			if i == 1 {
				decode = m.DecodeResponse
			}
			got, err := decode()
			if err != nil || reflect.TypeOf(got).Elem() != reflect.TypeOf(v) {
				t.Fatal(tc.method, err)
			}
			if i == 1 || tc.method != StatusGet && tc.method != SyncHead && tc.method != GroupLeave {
				m.Body = json.RawMessage("{}")
				if _, err := m.decode(i == 1); err != InvalidFrame {
					t.Fatal("empty payload", tc.method, i)
				}
			}
			m.Body = json.RawMessage(`{"device_id":"other"}`)
			if _, err := m.decode(i == 1); err != InvalidFrame {
				t.Fatal("unexpected field", tc.method)
			}
		}
	}
	for _, bad := range []struct {
		method   Method
		body     string
		response bool
	}{
		{SessionHello, strings.Replace(string(mustJSON(t, hello)), `,"busy":false`, "", 1), false},
		{GroupManifestSync, `{"from_generation":9,"next_generation":10,"has_more":true,"chain":[]}`, true},
		{GroupManifestSync, `{"from_generation":0}`, false},
		{UpdatePlan, `{"channel":" "}`, false},
		{UpdateCancel, `{"operation_id":"bad"}`, false},
		{SyncHead, `{"mailbox":"unknown"}`, false},
		{SyncHead, string(mustJSON(t, SyncHeadResponse{SyncHeader: header, BoxDigest: device})), true},
		{SyncHead, string(mustJSON(t, SyncHeadResponse{SyncHeader: header, BoxEnabled: true, BoxDigest: "bad"})), true},
		{SyncPull, `{"sync_revision":0,"key_gen":0}`, false},
		{SyncPush, strings.Replace(string(mustJSON(t, pkg)), `"gzip"`, `"unknown"`, 1), false},
		{SyncPush, `{"header":{},"sealed":"AQ==","signature":{}}`, false},
		{GroupLeave, `{"accepted":null}`, true},
	} {
		if _, err := (Message{1, bad.method, json.RawMessage(bad.body)}).decode(bad.response); err != InvalidFrame {
			t.Fatal("semantic validation", bad.method)
		}
	}
	if _, err := (Message{1, UpdateStart, json.RawMessage(`{"operation_id":"bad"}`)}).DecodeRequest(); err == nil {
		t.Fatal("invalid operation ID")
	}
	if _, err := (Message{1, SyncPush, json.RawMessage(`{"header":{"extra":1}}`)}).DecodeRequest(); err == nil {
		t.Fatal("extra nested field")
	}
	if _, err := DecodeError([]byte(`{"version":1,"method":"group.leave","code":"REVOKED"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeError([]byte(`{"version":1,"method":"group.leave","code":"UNKNOWN"}`)); err == nil {
		t.Fatal("unknown error")
	}
}

func TestCanonicalSignedDocuments(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want string
	}{
		{Manifest{GroupID: "a<&>", Generation: 1, SuiteVersion: 1, KeyGen: 1, Members: []Member{}, Revoked: []string{}}, `{"group_id":"a<&>","generation":1,"suite_version":1,"key_gen":1,"members":[],"revoked":[],"signature":{"suite_version":0,"sig_alg":"","signer_device_id":"","ed25519_sig":null,"mldsa65_sig":null}}`},
		{SyncHeader{1, "id", 3, 5, ""}, `{"suite_version":1,"mailbox_id":"id","key_gen":3,"sync_revision":5}`},
		{SyncHeadRequest{}, `{}`},
		{SyncHeadResponse{SyncHeader: SyncHeader{1, "id", 3, 5, ""}}, `{"suite_version":1,"mailbox_id":"id","key_gen":3,"sync_revision":5}`},
		{SyncHeader{1, "id", 3, 5, SyncEncodingGzip}, `{"suite_version":1,"mailbox_id":"id","key_gen":3,"sync_revision":5,"encoding":"gzip"}`},
		{Envelope{"id", []byte{1, 2, 3}}, `{"device_id":"id","wrapped":"AQID"}`},
	} {
		data, err := CanonicalJSON(tc.v)
		if err != nil || string(data) != tc.want {
			t.Fatal("canonical format changed", err)
		}
	}
}
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := CanonicalJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRPCEnumAllowlist(t *testing.T) {
	hello := SessionHelloRequest{1, 1, 1, 0, "linux", "amd64", "1", Stable, ManualOnly, false, ""}
	for _, bad := range []string{"bogus", "STABLE", "nightly", "manual", "cancelled", "pending "} {
		channel, capability := hello, hello
		channel.Channel = Channel(bad)
		capability.Capability = InstallCapability(bad)
		status := UpdateStatusResponse{"0123456789abcdef0123456789abcdef", OperationStatus(bad)}
		for _, tc := range []struct {
			method   Method
			response bool
			body     any
		}{
			{SessionHello, false, channel}, {SessionHello, true, capability}, {StatusGet, true, channel},
			{UpdatePlan, false, UpdatePlanRequest{Channel: Channel(bad)}}, {UpdatePlan, true, UpdatePlanResponse{"v1", InstallCapability(bad)}},
			{UpdateStart, true, status}, {UpdateStatus, true, status}, {UpdateCancel, true, status},
		} {
			if _, err := (Message{1, tc.method, mustJSON(t, tc.body)}).decode(tc.response); err != InvalidFrame {
				t.Fatal("accepted unknown enum", tc.method, bad)
			}
		}
	}
	for _, c := range []InstallCapability{"unattended", "local_auth_required", "manual_only"} {
		hello.Capability = c
		hello.Channel = Preview
		if err := hello.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []OperationStatus{"pending", "waiting", "downloading", "verifying", "restarting", "succeeded", "failed", "canceled", "deferred", "recovery_required"} {
		if !s.Valid() {
			t.Fatal(s)
		}
	}
}
