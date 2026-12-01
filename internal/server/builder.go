package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// Agent targets offered by the builder.
var buildTargets = []struct{ OS, Arch, Label string }{
	{"linux", "amd64", "Linux x86-64"},
	{"linux", "arm64", "Linux ARM64 (Pi 4/5, Graviton, Ampere)"},
	{"linux", "arm", "Linux ARMv7 (32-bit Pi)"},
	{"linux", "386", "Linux x86 (32-bit)"},
	{"windows", "amd64", "Windows x64"},
	{"windows", "arm64", "Windows ARM64"},
	{"windows", "386", "Windows x86 (32-bit)"},
	{"darwin", "arm64", "macOS Apple Silicon"},
	{"darwin", "amd64", "macOS Intel"},
	{"freebsd", "amd64", "FreeBSD x86-64 (TrueNAS CORE, pfSense, OPNsense)"},
}

type BuildSpec struct {
	OS, Arch      string
	Features      []string // features to include (empty = all)
	Server, Token string   // embedded defaults (optional)
	Fallback      string   // comma separated fallback URLs
	Pin           string
}

type BuildResult struct {
	Path     string
	SHA256   string
	Filename string
	Custom   bool // true if compiled with the exact feature set
}

type builder struct {
	s     *Server
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newBuilder(s *Server) *builder { return &builder{s: s, locks: map[string]*sync.Mutex{}} }

func (b *builder) toolchain() bool {
	if _, err := exec.LookPath("go"); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(b.s.cfg.AgentSrc, "cmd", "rmm-agent", "main.go"))
	return err == nil
}

func validTarget(osName, arch string) bool {
	for _, t := range buildTargets {
		if t.OS == osName && t.Arch == arch {
			return true
		}
	}
	return false
}

func normFeatures(f []string) []string {
	if len(f) == 0 {
		return append([]string{}, proto.AllFeatures...)
	}
	set := map[string]bool{"metrics": true}
	valid := map[string]bool{}
	for _, a := range proto.AllFeatures {
		valid[a] = true
	}
	for _, x := range f {
		if valid[x] {
			set[x] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func excludedFeatures(include []string) []string {
	inc := map[string]bool{}
	for _, f := range include {
		inc[f] = true
	}
	var out []string
	for _, f := range proto.AllFeatures {
		if f != "metrics" && !inc[f] {
			out = append(out, f)
		}
	}
	return out
}

// Build compiles (or reuses a cached) agent binary for the spec.
func (b *builder) Build(ctx context.Context, sp BuildSpec) (*BuildResult, error) {
	if !validTarget(sp.OS, sp.Arch) {
		return nil, errStatus(400, "unsupported target %s/%s", sp.OS, sp.Arch)
	}
	sp.Features = normFeatures(sp.Features)
	name := "poskill-agent"
	if sp.OS == "windows" {
		name += ".exe"
	}
	if !b.toolchain() {
		return b.prebuilt(sp, name)
	}
	keyRaw := strings.Join([]string{Version, sp.OS, sp.Arch, strings.Join(sp.Features, ","), sp.Server, sp.Token, sp.Pin, sp.Fallback, b.s.signingID(sp.OS)}, "|")
	sum := sha256.Sum256([]byte(keyRaw))
	key := hex.EncodeToString(sum[:])[:24]
	dir := filepath.Join(b.s.cfg.DataDir, "builds", key)
	out := filepath.Join(dir, name)

	b.mu.Lock()
	l := b.locks[key]
	if l == nil {
		l = &sync.Mutex{}
		b.locks[key] = l
	}
	b.mu.Unlock()
	l.Lock()
	defer l.Unlock()

	if _, err := os.Stat(out); err == nil {
		return finishBuild(out, sp, true)
	}
	os.MkdirAll(dir, 0o700)
	var tags []string
	for _, f := range excludedFeatures(sp.Features) {
		tags = append(tags, "no_"+f)
	}
	pkg := "github.com/nulljayden/poskillrmm/internal/agent"
	ld := fmt.Sprintf("-s -w -X %s.EmbeddedServer=%s -X %s.EmbeddedToken=%s -X %s.EmbeddedPin=%s -X %s.EmbeddedFallback=%s", pkg, sp.Server, pkg, sp.Token, pkg, sp.Pin, pkg, sp.Fallback)
	args := []string{"build", "-trimpath", "-ldflags", ld, "-o", out}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	args = append(args, "./cmd/rmm-agent")
	bctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(bctx, "go", args...)
	cmd.Dir = b.s.cfg.AgentSrc
	cmd.Env = append(os.Environ(), "GOOS="+sp.OS, "GOARCH="+sp.Arch, "CGO_ENABLED=0")
	if sp.Arch == "arm" {
		cmd.Env = append(cmd.Env, "GOARM=7")
	}
	start := time.Now()
	if o, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		log.Printf("agent build failed: %v\n%s", err, o)
		return nil, errStatus(500, "agent build failed: %v: %s", err, strings.TrimSpace(string(o)))
	}
	log.Printf("built agent %s/%s features=%v in %s", sp.OS, sp.Arch, sp.Features, time.Since(start).Round(time.Millisecond))
	if sp.OS == "windows" && b.s.signingID("windows") != "" {
		if err := b.s.signWindows(bctx, out); err != nil {
			os.RemoveAll(dir)
			return nil, errStatus(500, "code signing failed: %v", err)
		}
	}
	return finishBuild(out, sp, true)
}

func (b *builder) prebuilt(sp BuildSpec, name string) (*BuildResult, error) {
	p := filepath.Join(b.s.cfg.Prebuilt, fmt.Sprintf("poskill-agent-%s-%s", sp.OS, sp.Arch))
	if sp.OS == "windows" {
		p += ".exe"
	}
	if _, err := os.Stat(p); err != nil {
		return nil, errStatus(501, "no Go toolchain to build agents and no prebuilt binary at %s", p)
	}
	return finishBuild(p, sp, false)
}

func finishBuild(path string, sp BuildSpec, custom bool) (*BuildResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	fn := fmt.Sprintf("poskill-agent-%s-%s", sp.OS, sp.Arch)
	if sp.OS == "windows" {
		fn += ".exe"
	}
	return &BuildResult{Path: path, SHA256: hex.EncodeToString(h.Sum(nil)), Filename: fn, Custom: custom}, nil
}

// ---------- enrollment tokens ----------

type enrollToken struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Token     string   `json:"token"`
	Groups    []int64  `json:"groups"`
	Features  []string `json:"features"`
	Apps      []string `json:"apps"`
	Transport string   `json:"transport"`
	CreatedBy string   `json:"created_by"`
	CreatedAt int64    `json:"created_at"`
	ExpiresAt int64    `json:"expires_at"`
	MaxUses   int64    `json:"max_uses"`
	Uses      int64    `json:"uses"`
	Revoked   bool     `json:"revoked"`
}

func (s *Server) loadEnrollToken(token string) (*enrollToken, error) {
	t := &enrollToken{}
	var gj, fj, aj string
	var rev int
	err := s.db.QueryRow(`SELECT id,name,token,group_ids,features,transport,created_by,created_at,expires_at,max_uses,uses,revoked,apps FROM enroll_tokens WHERE token=?`, token).
		Scan(&t.ID, &t.Name, &t.Token, &gj, &fj, &t.Transport, &t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &t.MaxUses, &t.Uses, &rev, &aj)
	if err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(gj), &t.Groups)
	json.Unmarshal([]byte(fj), &t.Features)
	json.Unmarshal([]byte(aj), &t.Apps)
	if t.Apps == nil {
		t.Apps = []string{}
	}
	t.Revoked = rev == 1
	return t, nil
}

func (t *enrollToken) active() bool {
	return !t.Revoked && (t.ExpiresAt == 0 || t.ExpiresAt > now()) && (t.MaxUses == 0 || t.Uses < t.MaxUses)
}

func (s *Server) handleListEnrollTokens(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT token FROM enroll_tokens ORDER BY id DESC`)
	if err != nil {
		return err
	}
	var toks []string
	for rows.Next() {
		var t string
		rows.Scan(&t)
		toks = append(toks, t)
	}
	rows.Close()
	out := []*enrollToken{}
	for _, t := range toks {
		if et, err := s.loadEnrollToken(t); err == nil {
			out = append(out, et)
		}
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleCreateEnrollToken(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Name      string   `json:"name"`
		Groups    []int64  `json:"groups"`
		Features  []string `json:"features"`
		Apps      []string `json:"apps"`
		Transport string   `json:"transport"`
		Days      int      `json:"days"`
		MaxUses   int      `json:"max_uses"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Name == "" {
		req.Name = "Enrollment " + time.Now().Format("2006-01-02")
	}
	if req.Transport == "" {
		req.Transport = "auto"
	}
	var exp int64
	if req.Days > 0 {
		exp = now() + int64(req.Days)*86400
	}
	tok := randToken(24)
	feats := normFeatures(req.Features)
	if len(req.Apps) > 0 && !contains(feats, "software") {
		return errStatus(400, "installing apps with the agent needs the 'software' feature")
	}
	if req.Apps == nil {
		req.Apps = []string{}
	}
	_, err := s.db.Exec(`INSERT INTO enroll_tokens(name,token,group_ids,features,transport,created_by,created_at,expires_at,max_uses,apps) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		req.Name, tok, jsonStr(req.Groups), jsonStr(feats), req.Transport, p.Username, now(), exp, req.MaxUses, jsonStr(req.Apps))
	if err != nil {
		return err
	}
	s.audit(r, p, "enrolltoken.create", req.Name, map[string]any{"features": req.Features, "groups": req.Groups})
	writeJSON(w, map[string]string{"token": tok})
	return nil
}

func (s *Server) handleRevokeEnrollToken(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`UPDATE enroll_tokens SET revoked=1 WHERE id=?`, r.PathValue("id"))
	s.audit(r, p, "enrolltoken.revoke", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleBuilderInfo(w http.ResponseWriter, r *http.Request, p *Principal) error {
	writeJSON(w, map[string]any{
		"toolchain":  s.builder.toolchain(),
		"signed":     s.signingID("windows") != "",
		"targets":    buildTargets,
		"public_url": s.cfg.PublicURL,
		"all_urls":   s.allURLs(),
		"cert_pin":   s.certPin,
		"local_urls": s.cfg.LocalURLs,
		"tls_mode":   s.cfg.TLSMode,
	})
	return nil
}

func (s *Server) serveBuild(w http.ResponseWriter, r *http.Request, sp BuildSpec) error {
	res, err := s.builder.Build(r.Context(), sp)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+res.Filename+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Checksum-SHA256", res.SHA256)
	w.Header().Set("X-Agent-Custom-Build", strconv.FormatBool(res.Custom))
	http.ServeFile(w, r, res.Path)
	return nil
}

func (s *Server) handleBuildDownload(w http.ResponseWriter, r *http.Request, p *Principal) error {
	q := r.URL.Query()
	origin := s.requestOrigin(r)
	sp := BuildSpec{OS: q.Get("os"), Arch: q.Get("arch"), Server: origin, Pin: s.certPin, Fallback: s.fallbacksFor(origin)}
	if tok := q.Get("token"); tok != "" {
		et, err := s.loadEnrollToken(tok)
		if err != nil || !et.active() {
			return errStatus(400, "enrollment token invalid or inactive")
		}
		sp.Token, sp.Features = et.Token, et.Features
	} else if f := q.Get("features"); f != "" {
		sp.Features = strings.Split(f, ",")
	}
	s.audit(r, p, "agent.build", sp.OS+"/"+sp.Arch, sp.Features)
	return s.serveBuild(w, r, sp)
}

func (s *Server) handleTokenDownload(w http.ResponseWriter, r *http.Request) {
	et, err := s.loadEnrollToken(r.PathValue("token"))
	if err != nil || !et.active() {
		http.Error(w, "invalid or expired enrollment token", 403)
		return
	}
	sp := BuildSpec{OS: r.PathValue("os"), Arch: r.PathValue("arch"), Features: et.Features, Server: s.requestOrigin(r), Token: et.Token, Pin: s.certPin, Fallback: s.fallbacksFor(s.requestOrigin(r))}
	if err := s.serveBuild(w, r, sp); err != nil {
		writeErr(w, err)
	}
}

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	et, err := s.loadEnrollToken(r.PathValue("token"))
	if err != nil || !et.active() {
		http.Error(w, "invalid or expired enrollment token", 403)
		return
	}
	disabled := strings.Join(excludedFeatures(normFeatures(et.Features)), ",")
	ipmi := "0"
	for _, f := range et.Features {
		if f == "ipmi" {
			ipmi = "1"
		}
	}
	// Download from the address this script was fetched from (public name or LAN IP).
	dl := s.requestOrigin(r)
	host := stripPort(strings.TrimPrefix(dl, "https://"))
	insecure := "0"
	if s.cfg.TLSMode == "selfsigned" || (s.cfg.TLSMode != "proxy" && !strings.EqualFold(host, s.cfg.PublicHost())) {
		insecure = "1"
	}
	vars := strings.NewReplacer("{{SERVER}}", dl, "{{DL}}", dl, "{{FALLBACK}}", s.fallbacksFor(dl), "{{INSECURE}}", insecure,
		"{{TOKEN}}", et.Token, "{{PIN}}", s.certPin, "{{DISABLE}}", disabled, "{{TRANSPORT}}", et.Transport, "{{IPMI}}", ipmi)
	switch r.PathValue("script") {
	case "install.sh":
		w.Header().Set("Content-Type", "text/x-shellscript")
		io.WriteString(w, vars.Replace(installSH))
	case "install.ps1":
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, vars.Replace(installPS1))
	default:
		http.NotFound(w, r)
	}
}

const installSH = `#!/bin/sh
# PoskillRMM agent installer (Linux / macOS / FreeBSD)
set -e
SERVER="{{SERVER}}"
FALLBACK="{{FALLBACK}}"
DL="{{DL}}"
TOKEN="{{TOKEN}}"
PIN="{{PIN}}"
DISABLE="{{DISABLE}}"
TRANSPORT="{{TRANSPORT}}"
WANT_IPMI="{{IPMI}}"

if [ "$(id -u)" != "0" ]; then echo "Please run as root (sudo)." >&2; exit 1; fi
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  armv7*|armv6*|armhf) ARCH=arm ;;
  i386|i686) ARCH=386 ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac
mkdir -p /var/lib/poskillrmm
TMP=$(mktemp -d /var/lib/poskillrmm/setup.XXXXXX)
trap 'rm -rf "$TMP"' EXIT
URL="$DL/dl/$TOKEN/$OS/$ARCH"
echo "Downloading PoskillRMM agent for $OS/$ARCH (the first download of a build can take ~30s) ..."
# When downloading via a LAN IP / self-signed certificate the download skips CA
# validation; the agent itself then pins the certificate fingerprint ($PIN).
INSECURE=""
[ "{{INSECURE}}" = "1" ] && INSECURE="-k"
if command -v curl >/dev/null 2>&1; then
  curl -fsSL $INSECURE "$URL" -o "$TMP/poskill-agent"
elif command -v wget >/dev/null 2>&1; then
  [ "{{INSECURE}}" = "1" ] && INSECURE="--no-check-certificate"
  wget -q $INSECURE -O "$TMP/poskill-agent" "$URL"
else
  echo "curl or wget is required" >&2; exit 1
fi
chmod +x "$TMP/poskill-agent"
echo "Downloaded $(wc -c < "$TMP/poskill-agent") bytes; checking binary ..."
"$TMP/poskill-agent" version

IS_TRUENAS=0
{ [ -f /etc/version ] && grep -qi truenas /etc/version 2>/dev/null; } && IS_TRUENAS=1
command -v midclt >/dev/null 2>&1 && IS_TRUENAS=1
# TrueNAS ships ipmitool already and disables package managers - never touch them there.
if [ "$IS_TRUENAS" = "0" ] && [ "$WANT_IPMI" = "1" ] && ! command -v ipmitool >/dev/null 2>&1; then
  echo "Installing ipmitool (optional, for IPMI features) ..."
  (command -v apt-get >/dev/null && apt-get install -y -qq ipmitool) || \
  (command -v dnf >/dev/null && dnf install -y -q ipmitool) || \
  (command -v yum >/dev/null && yum install -y -q ipmitool) || \
  (command -v zypper >/dev/null && zypper -n -q in ipmitool) || \
  (command -v apk >/dev/null && apk add -q ipmitool) || \
  (command -v pacman >/dev/null && pacman -S --noconfirm ipmitool) || \
  (command -v pkg >/dev/null && pkg install -y ipmitool) || \
  (command -v brew >/dev/null && echo "skip brew as root") || true
fi

"$TMP/poskill-agent" install --server "$SERVER" --fallback "$FALLBACK" --token "$TOKEN" --pin "$PIN" --disable "$DISABLE" --transport "$TRANSPORT"
`

const installPS1 = `# PoskillRMM agent installer (Windows) - run in an elevated PowerShell
$ErrorActionPreference = 'Stop'
$server = '{{SERVER}}'
$fallback = '{{FALLBACK}}'
$dl = '{{DL}}'
$insecure = '{{INSECURE}}' -eq '1'
$token = '{{TOKEN}}'
$pin = '{{PIN}}'
$disable = '{{DISABLE}}'
$transport = '{{TRANSPORT}}'

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not ([Security.Principal.WindowsPrincipal]$id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
  throw 'Please run this from an elevated (Administrator) PowerShell.'
}
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$arch = 'amd64'
if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { $arch = 'arm64' }
elseif (-not [Environment]::Is64BitOperatingSystem) { $arch = '386' }
$url = "$dl/dl/$token/windows/$arch"
$tmp = Join-Path $env:TEMP 'poskill-agent-setup.exe'
Write-Host "Downloading PoskillRMM agent for windows/$arch ..."
if ($insecure -and $PSVersionTable.PSVersion.Major -ge 6) {
  Invoke-WebRequest -Uri $url -OutFile $tmp -SkipCertificateCheck -UseBasicParsing
} else {
  if ($insecure) {
    # Validate the self-signed server certificate against the pinned SHA-256 fingerprint.
    [Net.ServicePointManager]::ServerCertificateValidationCallback = {
      param($s, $c, $ch, $e)
      $sha = [Security.Cryptography.SHA256]::Create()
      $h = ([BitConverter]::ToString($sha.ComputeHash($c.GetRawCertData()))).Replace('-', '').ToLower()
      return $h -eq $pin
    }
  }
  (New-Object Net.WebClient).DownloadFile($url, $tmp)
}
& $tmp install --server $server --fallback $fallback --token $token --pin $pin --disable $disable --transport $transport
if ($LASTEXITCODE -ne 0) { throw "Agent install failed ($LASTEXITCODE)" }
Remove-Item $tmp -Force -ErrorAction SilentlyContinue
`

func stripPort(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}
