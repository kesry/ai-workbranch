package vpn

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesry/ai-workbranch/internal/config"
)

func TestParseZeroTierInfo(t *testing.T) {
	if got := parseZeroTierInfo("200 info 0123456789 1.16.2 ONLINE"); got != "0123456789" {
		t.Fatalf("解析 ZeroTier 节点 ID 失败: %q", got)
	}
	if got := parseZeroTierInfo("error"); got != "" {
		t.Fatalf("非法输出应返回空: %q", got)
	}
}

func TestTailscaleStatusParsing(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "tailscale")
	body := "#!/bin/sh\necho '{\"BackendState\":\"Running\",\"Self\":{\"HostName\":\"ai-workbranch\",\"TailscaleIPs\":[\"100.64.0.10\"]}}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := os.Getenv("PATH")
	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+oldPath); err != nil {
		t.Fatal(err)
	}
	defer os.Setenv("PATH", oldPath)

	m := NewManager(t.TempDir(), nil)
	st, err := m.tailscaleStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.BackendState != "Running" || len(st.Self.TailscaleIPs) != 1 || st.Self.TailscaleIPs[0] != "100.64.0.10" {
		t.Fatalf("解析 Tailscale 状态失败: %+v", st)
	}
}

func TestStatusDefaultsDisabled(t *testing.T) {
	m := NewManager(t.TempDir(), nil)
	st := m.Status()
	if st.Enabled || st.ZeroTier.Enabled || st.Tailscale.Enabled {
		t.Fatalf("默认应关闭内网穿透: %+v", st)
	}
}

func TestManagerApplyWithFakeBinaries(t *testing.T) {
	binDir := t.TempDir()
	scripts := map[string]string{
		"zerotier-one": "#!/bin/sh\nsleep 30\n",
		"zerotier-cli": `#!/bin/sh
for a in "$@"; do
  case "$a" in
    info) echo "200 info node123 1.16.2 ONLINE"; exit 0;;
    join) echo "200 join OK"; exit 0;;
    leave) echo "200 leave OK"; exit 0;;
    listnetworks) echo '[{"id":"0123456789abcdef","status":"OK","assignedAddresses":["10.0.0.2/24"]}]'; exit 0;;
  esac
done
echo "200 ok"
`,
		"tailscaled": `#!/bin/sh
for a in "$@"; do
  case "$a" in
    --socket=*) touch "${a#--socket=}";;
  esac
done
sleep 30
`,
		"tailscale": `#!/bin/sh
for a in "$@"; do
  case "$a" in
    status) echo '{"BackendState":"Running","Self":{"HostName":"ai-workbranch","TailscaleIPs":["100.64.0.10"]}}'; exit 0;;
    up) echo 'ok'; exit 0;;
    down) echo 'ok'; exit 0;;
  esac
done
echo 'ok'
`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	dataDir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.IntranetEnabled = true
	cfg.ZeroTierEnabled = true
	cfg.ZeroTierNetwork = "0123456789abcdef"
	cfg.TailscaleEnabled = true
	cfg.TailscaleAuthKey = "tskey-auth-test"
	cfg.TailscaleHostname = "ai-workbranch"
	if err := store.Set(cfg); err != nil {
		t.Fatal(err)
	}

	m := NewManager(dataDir, store)
	m.Start(context.Background())
	defer m.Close()

	waitFor := func(check func(Status) bool) bool {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if check(m.Status()) {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}
	if !waitFor(func(st Status) bool {
		return st.Enabled && st.ZeroTier.Running && st.ZeroTier.State == "OK" &&
			st.Tailscale.Running && st.Tailscale.State == "Running"
	}) {
		t.Fatalf("VPN 未启动: %+v", m.Status())
	}

	cfg = store.Get()
	cfg.IntranetEnabled = false
	if err := store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	m.Apply()
	if !waitFor(func(st Status) bool { return !st.Enabled }) {
		t.Fatalf("VPN 未关闭: %+v", m.Status())
	}
}
