//go:build !darwin && !linux && !windows

package shell

func preferredLanguages() []string { return nil }

func region() string { return "" }

func RegisterLinks() error { return nil }

func OnMain(fn func()) { fn() }

func (*Surface) WithNativeWindow(func(uintptr)) {}

func DecorationLayout() *string { return nil }

func hasInactiveHint() bool { return true }
