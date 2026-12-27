package ipc

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type goldenDoc struct {
	Proto  string       `json:"proto_ver"`
	Parent int          `json:"init_parent_pid"`
	Seed   string       `json:"token_seed"`
	Short  string       `json:"token_short"`
	Cases  []goldenCase `json:"cases"`
}
type goldenCase struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Expect  string `json:"expect"`
	Line    string `json:"line"`
	Error   string `json:"error"`
	Bytes   int    `json:"endpoint_bytes"`
	Keep    string `json:"keep"`
	KeepVal string `json:"keep_value"`
}

func TestContractLGolden(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "desktop", "test", "fixtures", "contract_l_golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "abababababababab") || strings.Contains(text, `"bootstrap_token":"abcd"`) {
		t.Fatal("fixture still has a token literal")
	}
	var doc goldenDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Proto != DesktopProtoV1 || doc.Parent != 4242 || doc.Seed == "" || doc.Short == "" || len(doc.Cases) != 18 {
		t.Fatalf("fixture header %+v cases %d", doc.Proto, len(doc.Cases))
	}
	sum := sha256.Sum256([]byte(doc.Seed))
	token := hex.EncodeToString(sum[:])
	if len(token) != 64 || strings.Contains(text, token) {
		t.Fatal("synthetic token was not produced at runtime")
	}
	seen := map[string]bool{}
	for _, item := range doc.Cases {
		seen[item.Name] = true
		line := strings.ReplaceAll(item.Line, "__SYNTHETIC_TOKEN_64HEX__", token)
		line = strings.ReplaceAll(line, "__SYNTHETIC_TOKEN_SHORT__", doc.Short)
		if item.Kind == "init" {
			checkInit(t, doc, item, line, token)
			continue
		}
		if item.Kind != "ready" {
			t.Fatalf("unknown case %s", item.Name)
		}
		checkReady(t, item, line)
	}
	for _, name := range []string{
		"init-ok", "init-unknown", "init-trailing", "init-missing", "init-null", "init-version", "init-token", "init-pubkey",
		"ready-uds", "ready-uds-100", "ready-uds-101", "ready-pipe", "ready-missing", "ready-null", "ready-extra", "ready-version", "ready-tcp", "ready-trailing",
	} {
		if !seen[name] {
			t.Fatalf("missing case %s", name)
		}
	}
	js, jsErr := desktopMtlsJS()
	if jsErr != nil {
		t.Fatal(jsErr)
	}
	if js != "" {
		acceptEncoder(t, encoderLine(t, js))
		feedReady(t, js)
	} else if os.Getenv("CONTRACT_L_READY_FILE") != "" {
		t.Fatal("production encoder js missing")
	}
	if path := os.Getenv("CONTRACT_L_READY_FILE"); path != "" {
		if err := os.WriteFile(path, readyLine(t), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
func checkInit(t *testing.T, doc goldenDoc, item goldenCase, line, token string) {
	t.Helper()
	got, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(line+"\n")), doc.Parent)
	if item.Expect == "accept" {
		if err != nil || got.ProtoVer != doc.Proto || got.ParentPID != doc.Parent || got.BootstrapToken != token || !strings.Contains(got.ClientPubKeyPEM, "BEGIN PUBLIC KEY") {
			t.Fatalf("%s fields err=%v proto=%s parent=%d token_len=%d", item.Name, err, got.ProtoVer, got.ParentPID, len(got.BootstrapToken))
		}
		return
	}
	if cat := initCat(err); cat != item.Error {
		t.Fatalf("%s category %q want %q (%v)", item.Name, cat, item.Error, err)
	}
}
func initCat(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrParentPIDMismatch):
		return "parent-pid"
	case strings.Contains(err.Error(), "trailing tokens"):
		return "trailing"
	case strings.Contains(err.Error(), "unknown field"):
		return "unknown-field"
	case strings.Contains(err.Error(), "unsupported proto_ver"):
		return "version"
	case strings.Contains(err.Error(), "bootstrap_token"):
		return "token"
	case strings.Contains(err.Error(), "client public key"):
		return "pubkey"
	default:
		return "invalid"
	}
}

func checkReady(t *testing.T, item goldenCase, line string) {
	t.Helper()
	frame, extra, cat := readyCat(line)
	if item.Expect == "accept" {
		if cat != "" || frame.Status != "READY" || frame.ProtoVer != DesktopProtoV1 || frame.ServerName != DesktopServerName {
			t.Fatalf("%s ready status=%s proto=%s transport=%s endpoint_len=%d server=%s category=%s",
				item.Name, frame.Status, frame.ProtoVer, frame.Transport, len(frame.Endpoint), frame.ServerName, cat)
		}
		if frame.Transport != "uds" && frame.Transport != "pipe" {
			t.Fatalf("%s transport %s", item.Name, frame.Transport)
		}
		if item.Bytes != 0 && len(frame.Endpoint) != item.Bytes {
			t.Fatalf("%s endpoint bytes %d", item.Name, len(frame.Endpoint))
		}
		if item.Keep != "" && fmt.Sprint(extra[item.Keep]) != item.KeepVal {
			t.Fatalf("%s keep %#v", item.Name, extra[item.Keep])
		}
		return
	}
	if cat != item.Error {
		t.Fatalf("%s category %q want %q", item.Name, cat, item.Error)
	}
}

func readyCat(line string) (DesktopReadyFrame, map[string]any, string) {
	var frame DesktopReadyFrame
	dec := json.NewDecoder(strings.NewReader(line))
	if err := dec.Decode(&frame); err != nil {
		if strings.Contains(line, `"endpoint":null`) || strings.Contains(err.Error(), "null") {
			return frame, nil, "null"
		}
		return frame, nil, "invalid"
	}
	var trail any
	if err := dec.Decode(&trail); !errors.Is(err, io.EOF) {
		return frame, nil, "trailing"
	}
	var extra map[string]any
	if err := json.Unmarshal([]byte(line), &extra); err != nil {
		return frame, nil, "invalid"
	}
	if strings.Contains(line, `"endpoint":null`) {
		return frame, extra, "null"
	}
	if frame.Status != "READY" || strings.TrimSpace(frame.ProtoVer) != DesktopProtoV1 {
		return frame, extra, "version"
	}
	if frame.Transport != "uds" && frame.Transport != "pipe" {
		return frame, extra, "transport"
	}
	if frame.ServerName != DesktopServerName || strings.Contains(frame.ServerName, ".local") {
		return frame, extra, "server"
	}
	ep := frame.Endpoint
	if ep == "" || strings.ContainsAny(ep, "\x00\r\n") || (frame.Transport == "uds" && (!strings.HasPrefix(ep, "/") || len(ep) > 100)) || (frame.Transport == "pipe" && !strings.HasPrefix(ep, `\\.\pipe\`)) {
		return frame, extra, "endpoint"
	}
	if frame.RootCACertPEM == "" || frame.RootCASPKISHA256 == "" || frame.ServerCertPEM == "" || frame.ServerCertFingerprint == "" || frame.SignedClientCertPEM == "" {
		return frame, extra, "missing"
	}
	return frame, extra, ""
}

func desktopMtlsJS() (string, error) {
	if override := strings.TrimSpace(os.Getenv("CONTRACT_L_MTLS_JS")); override != "" {
		info, err := os.Stat(override)
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("CONTRACT_L_MTLS_JS missing")
		}
		return override, nil
	}
	js := filepath.Join("..", "..", "packaging", "desktop", "dist", "main", "mtls_client.js")
	info, err := os.Stat(js)
	if err != nil || info.IsDir() {
		return "", nil
	}
	return js, nil
}

func encoderLine(t *testing.T, js string) string {
	t.Helper()
	cmd := exec.Command("node", "-e", `const m=require(process.argv[1]);process.stdout.write(m.bootstrapLine(m.buildBootstrapFrame()))`, js)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("encoder: %v", err)
	}
	return string(out)
}

func acceptEncoder(t *testing.T, line string) {
	t.Helper()
	var raw DesktopInitFrame
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(line)), raw.ParentPID)
	if err != nil || got != raw || got.ProtoVer != DesktopProtoV1 || len(got.BootstrapToken) != 64 {
		t.Fatalf("encoder mismatch err=%v proto=%s parent=%d token_len=%d", err, got.ProtoVer, got.ParentPID, len(got.BootstrapToken))
	}
	fmt.Fprintf(os.Stderr, "contract-l encoder accepted parent=%d token_len=%d pem=%d\n", got.ParentPID, len(got.BootstrapToken), len(got.ClientPubKeyPEM))
}

func readyLine(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	err := WriteDesktopReadyFrame(&buf, DesktopReadyFrame{
		Transport: "uds", Endpoint: "/tmp/tongtou.sock",
		RootCACertPEM: "ca", RootCASPKISHA256: "ab", ServerCertPEM: "srv",
		ServerCertFingerprint: "cd", SignedClientCertPEM: "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func feedReady(t *testing.T, js string) {
	t.Helper()
	dir := t.TempDir()
	linePath := filepath.Join(dir, "ready.json")
	wantPath := filepath.Join(dir, "want.json")
	if err := os.WriteFile(linePath, readyLine(t), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"status":"READY","proto_ver":"desktop-core.v1","transport":"uds","endpoint":"/tmp/tongtou.sock","server_name":"tongtou-core.internal","root_ca_cert_pem":"ca","root_ca_spki_sha256":"ab","server_cert_pem":"srv","server_cert_fingerprint":"cd","signed_client_cert_pem":"cli"}`)
	if err := os.WriteFile(wantPath, want, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `const fs=require('fs');const m=require(process.argv[1]);const f=m.parseReadyFrame(fs.readFileSync(process.argv[2],'utf8'));const w=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));for (const k of Object.keys(w)){if(f[k]!==w[k]){process.stderr.write(k+'\n');process.exit(2)}}`
	cmd := exec.Command("node", "-e", script, js, linePath, wantPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ready parser: %v %s", err, out)
	}
}
