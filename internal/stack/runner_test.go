package stack

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func TestHostNativeWorkspaceLifecycleWithoutDocker(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "demo-ws")
	if err := Init(base, Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "demo-ws",
	}); err != nil {
		t.Fatal(err)
	}

	svcDir := filepath.Join(root, "greeter")
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "greeter", "example.com/demo/greeter", []string{"http"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pack.Render(p)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(svcDir, ".goairix.yaml"), string(files[".goairix.yaml"].Data))
	writeTestFile(t, filepath.Join(svcDir, "configs/config.yaml"), "app:\n  name: greeter\nserver:\n  http:\n    enabled: true\n    host: 127.0.0.1\n    port: 8080\n")
	writeTestFile(t, filepath.Join(svcDir, "go.mod"), "module example.com/demo/greeter\n\ngo 1.26.11\n")
	writeTestFile(t, filepath.Join(svcDir, "main.go"), `package main

import (
	"bufio"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func main() {
	cfg := flag.String("config", "configs/config.yaml", "")
	flag.Parse()
	port := "8080"
	if f, err := os.Open(*cfg); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "port:") {
				port = strings.TrimSpace(strings.TrimPrefix(line, "port:"))
				break
			}
		}
		_ = f.Close()
	}
	msg := os.Getenv("GREETING_MSG")
	if msg == "" {
		msg = "v1"
	}
	http.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, msg)
	})
	fmt.Println("listening on 127.0.0.1:" + port)
	if err := http.ListenAndServe("127.0.0.1:"+port, nil); err != nil {
		os.Exit(1)
	}
}
`)
	writeTestFile(t, filepath.Join(root, "local", "greeter.env"), "GREETING_MSG=hello-native\n")

	if err := AttachService(t.Context(), root, "greeter", "greeter", func(a ServiceAttachment) (Service, error) {
		s := a.Binding
		s.EnvFile = "local/greeter.env"
		return s, nil
	}, false); err != nil {
		t.Fatal(err)
	}

	defer func() {
		_ = Down(t.Context(), root, true, locale.English, io.Discard)
	}()

	var out bytes.Buffer
	if err := Up(t.Context(), root, UpOptions{}, locale.English, &out); err != nil {
		t.Fatalf("Up failed: %v\noutput:\n%s", err, out.String())
	}

	status, err := CollectStatus(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Services) != 1 || !status.Services[0].Running || !status.Services[0].Ready {
		t.Fatalf("expected greeter running and ready, got: %+v", status.Services)
	}
	httpPort := status.Services[0].Ports.HTTP
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", httpPort))
	if err != nil {
		t.Fatalf("GET /ping failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "hello-native" {
		t.Fatalf("GET /ping = %q, want hello-native", string(body))
	}

	// Verify Restart picks up env change and switches PID cleanly.
	oldPID := status.Services[0].PID
	writeTestFile(t, filepath.Join(root, "local", "greeter.env"), "GREETING_MSG=restarted-v2\n")
	if err := Restart(t.Context(), root, "greeter", locale.English, &out); err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	status2, err := CollectStatus(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if status2.Services[0].PID == oldPID || !status2.Services[0].Running {
		t.Fatalf("expected new PID after restart, old=%d new=%+v", oldPID, status2.Services[0])
	}
	resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", httpPort))
	if err != nil {
		t.Fatalf("GET /ping after restart failed: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "restarted-v2" {
		t.Fatalf("GET /ping after restart = %q, want restarted-v2", string(body))
	}

	// Verify Logs reads the native process log file.
	var logBuf bytes.Buffer
	if err := Logs(t.Context(), root, "greeter", LogOptions{Tail: "20"}, &logBuf, &logBuf); err != nil {
		t.Fatalf("Logs failed: %v", err)
	}
	if !strings.Contains(logBuf.String(), "listening on 127.0.0.1:") {
		t.Fatalf("expected listening line in logs, got:\n%s", logBuf.String())
	}

	// Verify ResolveServiceEnv returns config path and env vars for IDE debugging.
	envInfo, err := ResolveServiceEnv(root, "greeter")
	if err != nil {
		t.Fatal(err)
	}
	if envInfo.Env["GREETING_MSG"] != "restarted-v2" || envInfo.Ports.HTTP != httpPort {
		t.Fatalf("unexpected ServiceEnv: %+v", envInfo)
	}

	// Verify Down stops the process cleanly.
	if err := Down(t.Context(), root, true, locale.English, &out); err != nil {
		t.Fatalf("Down failed: %v", err)
	}
	status3, err := CollectStatus(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if status3.Services[0].Running {
		t.Fatalf("expected greeter stopped after Down, got: %+v", status3.Services[0])
	}
}

func TestPIDStoreConcurrentUpdates(t *testing.T) {
	root := t.TempDir()
	const workers = 12
	var wg sync.WaitGroup
	stopReader := make(chan struct{})
	readerErr := make(chan error, 1)

	// Concurrently poll loadPIDStore like dash.refreshStatus while writers update pids.json.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopReader:
				return
			default:
				if _, err := loadPIDStore(root); err != nil {
					select {
					case readerErr <- err:
					default:
					}
					return
				}
			}
		}
	}()

	var writerWG sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		writerWG.Add(1)
		go func(idx int) {
			defer writerWG.Done()
			alias := fmt.Sprintf("svc-%02d", idx)
			err := updatePIDStore(t.Context(), root, func(s *pidStore) error {
				s.Processes[alias] = ProcessRecord{
					Alias: alias,
					PID:   10000 + idx,
				}
				return nil
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	writerWG.Wait()
	close(stopReader)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent updatePIDStore failed: %v", err)
	}
	select {
	case err := <-readerErr:
		t.Fatalf("concurrent loadPIDStore saw corrupted json: %v", err)
	default:
	}

	store, err := loadPIDStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Processes) != workers {
		t.Fatalf("expected %d process records after concurrent updates, got %d: %+v", workers, len(store.Processes), store.Processes)
	}
	for i := range workers {
		alias := fmt.Sprintf("svc-%02d", i)
		if rec, ok := store.Processes[alias]; !ok || rec.PID != 10000+i {
			t.Fatalf("missing or wrong record for %s: %+v", alias, rec)
		}
	}
}
