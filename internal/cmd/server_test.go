package cmd

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	localcmdconfig "github.com/turbot/flowpipe/internal/cmdconfig"
	"github.com/turbot/flowpipe/internal/log"
)

func TestServerCmdFlagDefaults(t *testing.T) {
	cmd := serverCmd()
	tests := map[string]string{
		"listen":        "local",
		"allowed-hosts": "",
	}
	for name, want := range tests {
		flag := cmd.Flags().Lookup(name)
		if flag == nil {
			t.Fatalf("flag %q is not defined", name)
		}
		if flag.DefValue != want {
			t.Errorf("flag %q default = %q, want %q", name, flag.DefValue, want)
		}
	}
}

// TestServerCmdEnvironment runs `flowpipe server`, up to the start of the server, and checks which environment variables
// change its settings
func TestServerCmdEnvironment(t *testing.T) {
	type settings struct {
		listen, output string
		port           int
	}
	tests := map[string]struct {
		env  map[string]string
		want settings
	}{
		"no variables":         {nil, settings{"local", "pretty", 7103}},
		"no prefix is ignored": {map[string]string{"LISTEN": "network", "PORT": "8111", "OUTPUT": "plain"}, settings{"local", "pretty", 7103}},
		"FLOWPIPE_ is used":    {map[string]string{"FLOWPIPE_LISTEN": "network", "FLOWPIPE_PORT": "8112"}, settings{"network", "pretty", 8112}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			// remove the FLOWPIPE_ variables of the machine that runs the test; Setenv puts them back at the end
			for _, entry := range os.Environ() {
				if key, _, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "FLOWPIPE_") {
					t.Setenv(key, "")
					os.Unsetenv(key)
				}
			}
			t.Setenv("FLOWPIPE_INSTALL_DIR", t.TempDir())
			t.Setenv("FLOWPIPE_UPDATE_CHECK", "false")
			for key, value := range test.env {
				t.Setenv(key, value)
			}
			viper.SetDefault("main.version", "0.0.0-test.0")
			localcmdconfig.SetAppSpecificConstants()

			root := rootCommand()
			server, _, err := root.Find([]string{"server"})
			if err != nil {
				t.Fatal(err)
			}
			var got settings
			server.Run = func(*cobra.Command, []string) {
				got = settings{viper.GetString("listen"), viper.GetString("output"), viper.GetInt("port")}
			}
			root.SetArgs([]string{"server"})
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("settings = %+v, want %+v", got, test.want)
			}
		})
	}
}

// runCLIEnv makes TestHelperRunCLI run the flowpipe command in place of a test
const runCLIEnv = "TEST_RUN_FLOWPIPE_CLI"

// TestHelperRunCLI is not a test. It lets a test run `flowpipe` as a process of its own, from the test binary: the
// arguments after "--" are those of the command.
func TestHelperRunCLI(t *testing.T) {
	if os.Getenv(runCLIEnv) == "" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"flowpipe"}, os.Args[i+1:]...)
			break
		}
	}
	viper.SetDefault("main.version", "0.0.0-test.0")
	localcmdconfig.SetAppSpecificConstants()
	log.SetDefaultLogger()
	RunCLI(context.Background())
}

// TestServerCmdRunningServer starts `flowpipe server` and calls its control API, so that each setting is followed from
// the command line or the environment to the server that runs
func TestServerCmdRunningServer(t *testing.T) {
	tests := map[string]struct {
		args      []string
		env       []string
		listening string
	}{
		"default listen, --allowed-hosts": {
			args:      []string{"--allowed-hosts", "proxy.example"},
			listening: "Listening on localhost, port ",
		},
		"--listen, FLOWPIPE_ALLOWED_HOSTS": {
			args:      []string{"--listen", "127.0.0.1"},
			env:       []string{"FLOWPIPE_ALLOWED_HOSTS=proxy.example"},
			listening: "Listening on 127.0.0.1, port ",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			server := startServer(t, test.env, test.args...)

			for host, want := range map[string]int{
				"localhost:" + server.port: http.StatusOK,
				"proxy.example":            http.StatusOK,
				"evil.example":             http.StatusForbidden,
			} {
				status, body, err := server.get("/api/latest/pipeline", host)
				if err != nil {
					t.Fatal(err)
				}
				if status != want {
					t.Errorf("Host %q: status = %d, want %d: %s", host, status, want, body)
				}
			}

			requireNotReachableFromNetwork(t, server.port)

			output := server.stop(t)
			if want := test.listening + server.port; !strings.Contains(output, want) {
				t.Errorf("output does not contain %q:\n%s", want, output)
			}
			if strings.Contains(output, "Warning:") {
				t.Errorf("a server that listens locally printed a warning:\n%s", output)
			}
		})
	}
}

type testServer struct {
	port       string
	cmd        *exec.Cmd
	outputPath string

	exited  chan struct{} // closed when the process has ended
	exitErr error         // how it ended, set before exited is closed
}

// startServer runs `flowpipe server` in an empty mod directory with its own install directory, and waits until the API
// answers. The machine's FLOWPIPE_ variables are not passed on.
func startServer(t *testing.T, env []string, args ...string) *testServer {
	t.Helper()

	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()

	dir := t.TempDir()
	server := &testServer{port: port, exited: make(chan struct{}), outputPath: filepath.Join(dir, "output")}
	outputFile, err := os.Create(server.outputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer outputFile.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	cliArgs := append([]string{"-test.run=^TestHelperRunCLI$", "--", "server", "--port", port, "--output", "plain"}, args...)
	server.cmd = exec.CommandContext(ctx, os.Args[0], cliArgs...)
	server.cmd.Dir = t.TempDir()
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "FLOWPIPE_") {
			server.cmd.Env = append(server.cmd.Env, entry)
		}
	}
	server.cmd.Env = append(server.cmd.Env, runCLIEnv+"=1", "HOME="+dir, "FLOWPIPE_INSTALL_DIR="+filepath.Join(dir, "install"), "FLOWPIPE_UPDATE_CHECK=false")
	server.cmd.Env = append(server.cmd.Env, env...)
	server.cmd.Stdout = outputFile
	server.cmd.Stderr = outputFile

	if err := server.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		server.exitErr = server.cmd.Wait()
		close(server.exited)
	}()
	// cancel kills a server that the test did not stop, and runs before the temporary directories are removed
	t.Cleanup(func() {
		cancel()
		select {
		case <-server.exited:
		case <-time.After(10 * time.Second):
		}
	})

	for {
		if _, _, err := server.get("/api/latest/service", "localhost:"+port); err == nil {
			return server
		}
		select {
		case <-server.exited:
			t.Fatalf("the server stopped before the API answered (%v):\n%s", server.exitErr, server.output(t))
		case <-ctx.Done():
			t.Fatalf("the API did not answer in time:\n%s", server.output(t))
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// get sends a GET request to the server with the given Host header
func (s *testServer) get(path, host string) (int, string, error) {
	request, err := http.NewRequest(http.MethodGet, "http://localhost:"+s.port+path, nil)
	if err != nil {
		return 0, "", err
	}
	request.Host = host
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return response.StatusCode, string(body), err
}

func (s *testServer) output(t *testing.T) string {
	t.Helper()
	output, err := os.ReadFile(s.outputPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

// stop interrupts the server, as Ctrl+C does, and returns what it printed
func (s *testServer) stop(t *testing.T) string {
	t.Helper()
	if err := s.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.exited:
		if s.exitErr != nil {
			t.Fatalf("the server did not stop cleanly (%v):\n%s", s.exitErr, s.output(t))
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the server did not stop:\n%s", s.output(t))
	}
	return s.output(t)
}

// requireNotReachableFromNetwork checks that no address of this machine other than a loopback one accepts a connection
// on the port. A machine with no network has none to try.
func requireNotReachableFromNetwork(t *testing.T, port string) {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		ip, ok := address.(*net.IPNet)
		if !ok || !ip.IP.IsGlobalUnicast() {
			continue
		}
		connection, err := net.DialTimeout("tcp", net.JoinHostPort(ip.IP.String(), port), time.Second)
		if err == nil {
			connection.Close()
			t.Errorf("the server accepts connections on %s", ip.IP)
		}
	}
}
