package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

// await bridges a native async service to a worker. Completion may arrive
// after the caller or the application has gone away.
func await[T any](ctx context.Context, start func(*core.Scope, func(T, error))) (T, error) {
	type result struct {
		value T
		err   error
	}
	var zero T
	a := Current()
	if a == nil {
		return zero, errors.New("desktop unavailable")
	}
	done := make(chan result, 1)
	a.Post(func() {
		if ctx.Err() == nil {
			start(a.scope, func(v T, err error) { done <- result{v, err} })
		}
	})
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-a.ctx.Done():
		return zero, a.ctx.Err()
	}
}

func Resources() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" {
		return filepath.Join(filepath.Dir(dir), "Resources"), nil
	}
	// NSGo packages resources beside the executable on Windows and Linux.
	for _, root := range []string{dir, filepath.Join(dir, "resources")} {
		if info, err := os.Stat(filepath.Join(root, "bin")); err == nil && info.IsDir() {
			return root, nil
		}
	}
	if buildinfo.Current().Development {
		return filepath.Abs("resources")
	}
	return dir, nil
}

func CacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, buildinfo.Current().DataDirID), nil
}

func PickPath(directory bool, start string) (*string, error) {
	return await(Context(), func(cx *core.Scope, done func(*string, error)) {
		if directory {
			cx.PickDirectories(core.PickDirectoriesOptions{Start: start}, func(dirs []core.Directory, err error) {
				if err != nil || len(dirs) == 0 {
					done(nil, err)
					return
				}
				done(&dirs[0].Path, nil)
			})
		} else {
			cx.PickFiles(core.PickFilesOptions{Start: start}, func(files []core.File, err error) {
				if err != nil || len(files) == 0 {
					done(nil, err)
					return
				}
				done(&files[0].Path, nil)
			})
		}
	})
}

func Save(ctx context.Context, name string, data []byte, path string) (*string, error) {
	return await(ctx, func(cx *core.Scope, done func(*string, error)) {
		cx.SaveFile(core.SaveOptions{Name: name, Data: data, Path: path}, func(saved bool, dest string, err error) {
			if err != nil || !saved {
				done(nil, err)
				return
			}
			done(&dest, nil)
		})
	})
}

func OpenURL(u string) error {
	_, err := await(Context(), func(cx *core.Scope, done func(bool, error)) {
		cx.OpenURL(u, func(opened bool) {
			if !opened {
				done(false, errors.New("the system declined the URL"))
				return
			}
			done(true, nil)
		})
	})
	return err
}

func WriteClipboard(text string) error {
	ctx, cancel := context.WithTimeout(Context(), 3*time.Second)
	defer cancel()
	got, err := await(ctx, func(cx *core.Scope, done func(string, error)) {
		cx.SetClipboard(text)
		cx.ReadClipboard(func(value string) { done(value, nil) })
	})
	if err == nil && got != text {
		return errors.New("the clipboard did not retain the requested text")
	}
	return err
}

type LoginItem struct{}

func (LoginItem) Enabled() (bool, error) {
	ctx, cancel := context.WithTimeout(Context(), 5*time.Second)
	defer cancel()
	return await(ctx, func(cx *core.Scope, done func(bool, error)) {
		desktop.LaunchAtLogin(cx, func(on bool) { done(on, nil) })
	})
}

func (l LoginItem) SetEnabled(on bool) error {
	a := Current()
	if err := a.Do(a.ctx, func() error { desktop.SetLaunchAtLogin(a.scope, on); return nil }); err != nil {
		return err
	}
	actual, err := l.Enabled()
	if err == nil && actual != on {
		return errors.New("the system did not apply the login item change")
	}
	return err
}

func SetAppearance(theme string) {
	v := core.AppearanceSystem
	switch theme {
	case "dark":
		v = core.AppearanceDark
	case "light":
		v = core.AppearanceLight
	}
	if a := Current(); a != nil {
		a.Post(func() { a.scope.SetAppearance(v) })
	}
}

func Cursor(ctx context.Context) (core.Point, bool) {
	p, err := await(ctx, func(cx *core.Scope, done func(core.Point, error)) {
		desktop.CursorPoint(cx, func(p core.Point, ok bool) {
			if !ok {
				done(p, errors.New("cursor unavailable"))
				return
			}
			done(p, nil)
		})
	})
	return p, err == nil
}

func IdleTime(ctx context.Context) (float64, bool) {
	v, err := await(ctx, func(cx *core.Scope, done func(time.Duration, error)) {
		desktop.IdleTime(cx, func(d time.Duration, ok bool) {
			if !ok {
				done(0, errors.New("idle time unavailable"))
				return
			}
			done(d, nil)
		})
	})
	return v.Seconds(), err == nil
}
