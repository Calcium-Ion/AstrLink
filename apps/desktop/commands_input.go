package main

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/service"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
)

type inputWindows interface {
	PresentCredentialApproval(context.Context, credentialbroker.BrokerApproval, credentialbroker.Review)
	ReserveRemoteApproval(context.Context, credentialbroker.BrokerApproval, credentialbroker.Review) (present func(), busy bool)
}

// Private to the host. Neither native callback is a WebView command.
type inputCoordinator struct {
	windows inputWindows
	service atomic.Pointer[service.Service]
}

func (c *inputCoordinator) present(ctx context.Context, view credentialbroker.BrokerApproval, review credentialbroker.Review) {
	// Start discovery independently of the local slot (which may be queued).
	// A missing service at startup means local-only for this review.
	s := c.service.Load()
	if s == nil {
		review.Unavailable = review.Dismiss
		c.windows.PresentCredentialApproval(ctx, view, review)
		return
	}
	unavailable := make(chan struct{})
	review.Unavailable = sync.OnceFunc(func() { close(unavailable) })
	go func() {
		// done covers every send, including in-flight ACKs and accepted
		// peers. Join it with local failure in either order. Never cancel
		// while enumeration is still running.
		_, done := s.ForwardPrivateInput(ctx, view, review.DecideRemote)
		select {
		case <-ctx.Done():
			return
		case <-done:
		}
		select {
		case <-ctx.Done():
		case <-unavailable:
			if ctx.Err() == nil {
				review.Dismiss()
			}
		}
	}()
	c.windows.PresentCredentialApproval(ctx, view, review)
}

func (c *inputCoordinator) ReserveRemoteInput(ctx context.Context, req connect.InputRequestBody, view credentialbroker.BrokerApproval, answer func(connect.InputAnswerBody) error) (func(), bool) {
	// Closing the native UI must not cancel the transport mid-answer.
	display, closeDisplay := context.WithCancel(ctx)
	var sending sync.Mutex
	submit := func(a credentialbroker.BrokerAnswer) error {
		// Don't queue competing decisions. A user close during a failed
		// attempt still has to retire this display after the attempt ends.
		if a.Source == "dismiss" {
			sending.Lock()
		} else if !sending.TryLock() {
			return connect.Busy
		}
		defer sending.Unlock()
		if display.Err() != nil {
			return connect.Expired
		}
		body, err := credentialbroker.EncodeRemoteAnswer(view, req.RequestID, req.KeyGen, a)
		if err != nil {
			return err
		}
		defer body.Manual.Clear()
		if err := answer(body); err != nil {
			return err // Leave a live review open for a retry.
		}
		closeDisplay()
		return nil
	}
	// Closing or losing just this display retires this peer, never the
	// request on the origin. Network I/O must stay off the native graph.
	dismiss := func() {
		go func() { _ = submit(credentialbroker.BrokerAnswer{Source: "dismiss"}) }()
	}
	present, busy := c.windows.ReserveRemoteApproval(display, view, credentialbroker.Review{
		Decide: submit, Dismiss: dismiss, Unavailable: dismiss,
	})
	if busy || present == nil {
		closeDisplay()
	}
	return present, busy
}
