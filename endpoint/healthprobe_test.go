package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mcp-proxy/config"
	"mcp-proxy/registry"
)

func TestBuildProbeURL(t *testing.T) {
	cases := []struct {
		base, doc string
		ok        bool
		want      string
	}{
		{"http://h", "/openapi.json", true, "http://h/openapi.json"},
		{"http://h/", "openapi.json", true, "http://h/openapi.json"},
		{"http://h/", "/openapi.json", true, "http://h/openapi.json"},
		{"http://h//", "//openapi.json", true, "http://h/openapi.json"},
		{"  ", "/openapi.json", false, ""},
		{"http://h", "  ", false, ""},
	}
	for _, c := range cases {
		got, ok := buildProbeURL(c.base, c.doc)
		if ok != c.ok || got != c.want {
			t.Errorf("buildProbeURL(%q,%q) = %q,%v ; want %q,%v",
				c.base, c.doc, got, ok, c.want, c.ok)
		}
	}
}

func TestSummarizeProbeErr(t *testing.T) {
	if got := summarizeProbeErr(nil); got != "" {
		t.Errorf("nil err should produce empty string, got %q", got)
	}
	if got := summarizeProbeErr(context.DeadlineExceeded); got != "timeout" {
		t.Errorf("DeadlineExceeded should map to timeout, got %q", got)
	}
	if got := summarizeProbeErr(errors.New("dial tcp 127.0.0.1:1: connect: connection refused")); got != "connection refused" {
		t.Errorf("refused mapping wrong (linux msg): %q", got)
	}
	winMsg := "Get \"http://x\": dial tcp 127.0.0.1:1: connectex: No connection could be made because the target machine actively refused it."
	if got := summarizeProbeErr(errors.New(winMsg)); got != "connection refused" {
		t.Errorf("refused mapping wrong (windows msg): %q", got)
	}
	if got := summarizeProbeErr(errors.New("dial tcp: lookup nope: no such host")); got != "dns lookup failed" {
		t.Errorf("dns mapping wrong: %q", got)
	}
	custom := errors.New("upstream returned weird response")
	if got := summarizeProbeErr(custom); got != custom.Error() {
		t.Errorf("unknown err should pass through, got %q", got)
	}
}

// helper: 临时往 registry 塞一个 entry,Cleanup 自动移除,避免影响别的 case。
func injectEntry(t *testing.T, name, baseURL, docPath string) *registry.Entry {
	t.Helper()
	cfg := &config.InstanceConfig{}
	cfg.Endpoint.Name = name
	cfg.Endpoint.BaseURL = baseURL
	cfg.Endpoint.DocPath = docPath
	registry.Global.AddOrReplace(nil, cfg, nil)
	t.Cleanup(func() { registry.Global.RemoveByService(name) })
	entry := registry.Global.FindByService(name)
	if entry == nil {
		t.Fatalf("entry %q was not registered", name)
	}
	return entry
}

func TestHealthProbe_OK(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"openapi":"3.0.0"}`))
	}))
	defer srv.Close()

	entry := injectEntry(t, "probe-ok", srv.URL, "/openapi.json")

	hp := NewHealthProbe(0, 2*time.Second)
	hp.probeOne(context.Background(), entry)

	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected exactly one upstream call, got %d", hits)
	}
	got := entry.Probe()
	if !got.OK {
		t.Errorf("expected OK probe, got Err=%q", got.Err)
	}
	if got.At.IsZero() {
		t.Error("ProbeStatus.At should be set")
	}
	if got.Duration <= 0 {
		t.Error("ProbeStatus.Duration should be > 0")
	}
}

func TestHealthProbe_HTTP5xx_MappedToYellow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()

	entry := injectEntry(t, "probe-5xx", srv.URL, "/openapi.json")

	hp := NewHealthProbe(0, 2*time.Second)
	hp.probeOne(context.Background(), entry)

	got := entry.Probe()
	if got.OK {
		t.Fatalf("5xx should not be OK")
	}
	if !strings.Contains(got.Err, "502") {
		t.Errorf("expected status code in Err, got %q", got.Err)
	}
}

func TestHealthProbe_ConnRefused(t *testing.T) {
	// 立刻关掉的 server 留下的 URL 在所有平台上都会立刻返回 connection
	// refused / EOF / WSAECONNREFUSED, summarizeProbeErr 会归一成
	// "connection refused"。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	entry := injectEntry(t, "probe-refused", url, "/openapi.json")

	hp := NewHealthProbe(0, 1*time.Second)
	hp.probeOne(context.Background(), entry)

	got := entry.Probe()
	if got.OK {
		t.Fatalf("expected probe to fail against closed server")
	}
	if got.Err == "" {
		t.Error("expected non-empty Err on failed probe")
	}
}

func TestHealthProbe_MissingURL(t *testing.T) {
	entry := injectEntry(t, "probe-missing", "", "")

	hp := NewHealthProbe(0, 0)
	hp.probeOne(context.Background(), entry)

	got := entry.Probe()
	if got.OK {
		t.Fatal("missing URL must not be OK")
	}
	if !strings.Contains(got.Err, "missing") {
		t.Errorf("expected 'missing' in Err, got %q", got.Err)
	}
}

func TestHealthProbe_StartStop_RunsAtLeastOneRound(t *testing.T) {
	// 起一个能保证拉得到的 server,再起一个一定拉不到的 server,
	// 验证 Start 跑完首轮探测后两个 entry 都有 ProbeStatus.At 非零。
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer okSrv.Close()

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	badURL := badSrv.URL
	badSrv.Close()

	okEntry := injectEntry(t, "probe-loop-ok", okSrv.URL, "/openapi.json")
	badEntry := injectEntry(t, "probe-loop-bad", badURL, "/openapi.json")

	hp := NewHealthProbe(time.Hour, 2*time.Second) // ticker 间隔故意大,只验首轮
	hp.Start(context.Background())
	defer hp.Stop()

	// 等首轮完成。两个 probe 并发跑,等到两边都写过即可。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !okEntry.Probe().At.IsZero() && !badEntry.Probe().At.IsZero() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if !okEntry.Probe().OK {
		t.Errorf("ok entry should be OK after first round")
	}
	if badEntry.Probe().OK {
		t.Errorf("bad entry should NOT be OK after first round")
	}
}

func TestProbeStatus_ConcurrentReadWriteIsRaceFree(t *testing.T) {
	// 用 -race 跑这个 case,如果 Entry.SetProbe / Probe 的锁有问题
	// race detector 会报警。对手是 100 goroutine 同时读+写,持续 100ms。
	cfg := &config.InstanceConfig{}
	cfg.Endpoint.Name = fmt.Sprintf("race-%d", time.Now().UnixNano())
	registry.Global.AddOrReplace(nil, cfg, nil)
	entry := registry.Global.FindByService(cfg.Endpoint.Name)
	t.Cleanup(func() { registry.Global.RemoveByService(cfg.Endpoint.Name) })

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					entry.SetProbe(registry.ProbeStatus{OK: true, At: time.Now()})
				}
			}
		}()
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = entry.Probe()
				}
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}
