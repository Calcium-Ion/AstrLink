package main

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/controlapi"
	"github.com/QuantumNous/astrlink/core/internal/ingress"
)

func TestConnectSyncOnlyOnDesktopControlListener(t *testing.T) {
	const token = "test-desktop-control-bearer"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	core, err := openPersistentCore(ctx, persistentOptions{
		dataDirectory: shortDataDir(t), controlToken: token,
		maxConcurrentInspections: ingress.DefaultMaxConcurrentInspections,
		testNetwork:              offlineNetwork(t), shutdown: cancel, logf: t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := core.close(); err != nil {
			t.Error(err)
		}
	}()
	status := httptest.NewRequest("GET", controlapi.ConnectSyncStatusPath+"?group_id=0123456789abcdef0123456789abcdef", nil)
	status.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	core.control.ServeHTTP(w, status)
	if w.Code != 200 {
		t.Fatal("desktop status", w.Code)
	}
	// Let requests reach the inference router even with a valid credential.
	gateway := core.gateway
	gateway.AccessTokenAuthenticator = ingress.AccessTokenAuthenticatorFunc(func(context.Context, string) (contract.AccessTokenID, error) {
		return "access_token_test", nil
	})
	handler, err := ingress.NewNetworkProduction(gateway)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{controlapi.ConnectSyncStatusPath, controlapi.ConnectSyncScopePath, controlapi.ConnectSyncExportPath, controlapi.ConnectSyncAckPath, controlapi.ConnectSyncResetPath, controlapi.ConnectSyncPreviewPath, controlapi.ConnectSyncApplyPath} {
		method := "POST"
		if path == controlapi.ConnectSyncStatusPath {
			method = "GET"
		}
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("inference %s: %d", path, w.Code)
		}
	}
}
