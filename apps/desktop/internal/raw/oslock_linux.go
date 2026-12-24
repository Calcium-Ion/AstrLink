package raw

import (
	"context"
	"log"
	"os"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	logind            = "org.freedesktop.login1"
	logindPath        = dbus.ObjectPath("/org/freedesktop/login1")
	logindManager     = "org.freedesktop.login1.Manager"
	logindSession     = "org.freedesktop.login1.Session"
	propertiesChanged = "org.freedesktop.DBus.Properties.PropertiesChanged"
)

// watchSession follows logind on the system bus: the Lock signal of this
// process's session, which loginctl lock-session and display managers send,
// and its LockedHint, which screen lockers set.
func watchSession(ctx context.Context, lock func(reason string)) {
	var buses sync.WaitGroup
	buses.Go(func() { watchScreenSaver(ctx, lock) })
	buses.Go(func() { watchLogind(ctx, lock) })
	buses.Wait()
}

func watchLogind(ctx context.Context, lock func(string)) {
	conn, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		log.Printf("astrlink: logind is unavailable, so raw content locks on the screen saver and after idle time only: %v", err)
		return
	}
	defer conn.Close()
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	if err := conn.AddMatchSignal(dbus.WithMatchSender(logind), dbus.WithMatchObjectPath(logindPath), dbus.WithMatchInterface(logindManager), dbus.WithMatchMember("PrepareForSleep")); err != nil {
		log.Printf("astrlink: observe system sleep: %v", err)
	}
	session, ok := ownSession(conn)
	if ok {
		if err := conn.AddMatchSignal(
			dbus.WithMatchSender(logind),
			dbus.WithMatchObjectPath(session),
			dbus.WithMatchInterface(logindSession),
			dbus.WithMatchMember("Lock"),
		); err != nil {
			log.Printf("astrlink: unable to follow this logind session's lock: %v", err)
		}
		if err := conn.AddMatchSignal(
			dbus.WithMatchSender(logind),
			dbus.WithMatchObjectPath(session),
			dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
			dbus.WithMatchMember("PropertiesChanged"),
			dbus.WithMatchArg(0, logindSession),
		); err != nil {
			log.Printf("astrlink: unable to follow this logind session's locked hint: %v", err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case signal, open := <-signals:
			if !open {
				return
			}
			if preparingForSleep(signal) {
				lock("sleep")
			} else if ok && sessionLocked(signal, session) {
				lock("screen lock")
			}
		}
	}
}

func preparingForSleep(signal *dbus.Signal) bool {
	return signal != nil && signal.Path == logindPath && signal.Name == logindManager+".PrepareForSleep" && len(signal.Body) == 1 && signal.Body[0] == true
}

func watchScreenSaver(ctx context.Context, lock func(string)) {
	conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		log.Printf("astrlink: observe screen saver: %v", err)
		return
	}
	defer conn.Close()
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	for _, name := range []string{"org.gnome.ScreenSaver", "org.freedesktop.ScreenSaver"} {
		if err := conn.AddMatchSignal(dbus.WithMatchInterface(name), dbus.WithMatchMember("ActiveChanged")); err != nil {
			log.Printf("astrlink: observe %s: %v", name, err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case s, open := <-signals:
			if !open {
				return
			}
			if s != nil && len(s.Body) == 1 && s.Body[0] == true {
				lock("screen lock")
			}
		}
	}
}

// ownSession is the logind session this process runs in.
func ownSession(conn *dbus.Conn) (dbus.ObjectPath, bool) {
	var session dbus.ObjectPath
	err := conn.Object(logind, logindPath).
		Call(logindManager+".GetSessionByPID", 0, uint32(os.Getpid())).Store(&session)
	if err != nil {
		log.Printf("astrlink: unable to find this logind session: %v", err)
		return "", false
	}
	return session, true
}

// sessionLocked reports whether signal says session locked: its Lock
// signal, or LockedHint turning true.
func sessionLocked(signal *dbus.Signal, session dbus.ObjectPath) bool {
	if signal == nil || signal.Path != session {
		return false
	}
	switch signal.Name {
	case logindSession + ".Lock":
		return true
	case propertiesChanged:
		if len(signal.Body) < 2 {
			return false
		}
		if iface, _ := signal.Body[0].(string); iface != logindSession {
			return false
		}
		changed, _ := signal.Body[1].(map[string]dbus.Variant)
		hint, ok := changed["LockedHint"]
		if !ok {
			return false
		}
		locked, _ := hint.Value().(bool)
		return locked
	}
	return false
}
