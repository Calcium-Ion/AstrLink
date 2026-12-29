package agentinput

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/localtls"
)

// A program implementing the ASKPASS convention invokes this same helper
// with the prompt as its sole argument. The random capability is scoped to
// this child. Never set it in the shell, agent or desktop environment.
const callbackEnv = "ASTRLINK_ASKPASS_ONCE"

const sudoSocketPrefix = "/tmp/astrlink-askpass-"
const wslSudoPrefix = "wsl-sudo-"

type askpass struct {
	listener  net.Listener
	ticket    string
	wsl       bool
	sudo      bool
	remaining int
}

func prepareAskpass(cmd *exec.Cmd, wsl, sudo bool) (*askpass, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, ErrProgram
	}
	cert, pin, err := localtls.Certificate()
	if err != nil {
		return nil, ErrProgram
	}
	network, addr := "tcp4", "127.0.0.1:0"
	if sudo && !wsl {
		network, addr = "unix", sudoSocketPrefix+rand.Text()
	}
	ln, err := tls.Listen(network, addr, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}})
	if err != nil {
		return nil, ErrProgram
	}
	a := &askpass{listener: ln, ticket: rand.Text(), wsl: wsl, sudo: sudo}
	if network == "tcp4" {
		addr = strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	}
	if sudo {
		if wsl {
			addr = wslSudoPrefix + addr
			cmd.Env = append(cmd.Env, "WSLENV=SUDO_ASKPASS/up:"+callbackEnv)
		} else if os.Chmod(addr, 0600) != nil {
			a.close()
			return nil, ErrProgram
		}
		cmd.Env = append(cmd.Env, "SUDO_ASKPASS="+exe)
	} else {
		cmd.Env = append(cmd.Env, "SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE=force")
	}
	cmd.Env = append(cmd.Env, callbackEnv+"="+addr+":"+a.ticket+":"+pin)
	if a.wsl && !sudo {
		// Convert the Windows path using the distribution's mount root.
		// Only the per-command callback is permitted to cross back via interop.
		cmd.Env = append(cmd.Env, "WSLENV=SSH_ASKPASS/up:SSH_ASKPASS_REQUIRE/u:"+callbackEnv+":SSH_ASKPASS_PROMPT/w")
	}
	return a, nil
}

func (a *askpass) close() { _ = a.listener.Close() }

func (a *askpass) accept(ctx context.Context, match string, pid int) (net.Conn, error) {
	stop := context.AfterFunc(ctx, a.close)
	defer stop()
	conn, err := a.listener.Accept()
	a.remaining--
	if a.remaining <= 0 {
		a.close()
	}
	if err != nil {
		return nil, ErrPrompt
	}
	if a.sudo && !sudoPeer(conn.(*tls.Conn).NetConn(), pid) {
		_ = conn.Close()
		return nil, ErrPrompt
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReaderSize(conn, 1024).ReadSlice('\n')
	fields := bytes.SplitN(bytes.TrimSuffix(line, []byte{'\n'}), []byte{0}, 3)
	if err != nil || len(fields) != 3 || subtle.ConstantTimeCompare(fields[0], []byte(a.ticket)) != 1 ||
		(!a.wsl && string(fields[1]) != strconv.Itoa(pid)) || !bytes.Equal(fields[2], []byte(match)) || ctx.Err() != nil {
		_ = conn.Close()
		return nil, ErrPrompt
	}
	_ = conn.SetDeadline(time.Now().Add(130 * time.Second))
	return conn, nil
}

// AnswerPrompt runs only as the direct ASKPASS callback. It has no access
// to the desktop broker. Its stdout belongs to the requesting client.
func AnswerPrompt(ctx context.Context, args []string, output io.Writer) error {
	addr, parts, ok := strings.Cut(os.Getenv(callbackEnv), ":")
	ticket, pin, hasPin := strings.Cut(parts, ":")
	if !ok || !hasPin || len(ticket) < 26 || len(ticket) > 64 || len(args) != 1 || os.Getenv("SSH_ASKPASS_PROMPT") != "" {
		return ErrPrompt
	}
	network := "tcp4"
	addr, wslSudo := strings.CutPrefix(addr, wslSudoPrefix)
	name, unixSudo := strings.CutPrefix(addr, sudoSocketPrefix)
	if unixSudo || wslSudo {
		// sudo puts its own pipe on stdout. Never answer on a terminal or
		// redirect the response to a file, even with a valid callback token.
		st, err := os.Stdout.Stat()
		if wslSudo != (runtime.GOOS == "windows") || unixSudo && (wslSudo || !commandName.MatchString(name)) || output != os.Stdout ||
			err != nil || st.Mode()&os.ModeNamedPipe == 0 {
			return ErrPrompt
		}
	}
	if unixSudo {
		network = "unix"
	} else {
		n, err := strconv.ParseUint(addr, 10, 16)
		if err != nil || n == 0 {
			return ErrPrompt
		}
		addr = "127.0.0.1:" + strconv.Itoa(int(n))
	}
	prompt := strings.TrimRight(args[0], " \t")
	if !Visible(prompt, 160) {
		return ErrPrompt
	}
	conn, err := (&tls.Dialer{NetDialer: &net.Dialer{Timeout: 3 * time.Second}, Config: localtls.Client(pin)}).DialContext(ctx, network, addr)
	if err != nil {
		return ErrPrompt
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(130 * time.Second))
	if _, err = io.WriteString(conn, ticket+"\x00"+strconv.Itoa(os.Getppid())+"\x00"+prompt+"\n"); err != nil {
		return ErrPrompt
	}
	input, err := io.ReadAll(io.LimitReader(conn, 8194))
	defer clear(input)
	if err != nil || len(input) < 2 || len(input) > 8193 || input[len(input)-1] != '\n' || bytes.ContainsAny(input[:len(input)-1], "\x00\r\n") {
		return ErrPrompt
	}
	_, err = output.Write(input)
	return err
}
