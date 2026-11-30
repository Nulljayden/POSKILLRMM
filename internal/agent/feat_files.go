//go:build !no_files

package agent

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/nulljayden/poskillrmm/internal/proto"
	"github.com/shirou/gopsutil/v4/disk"
)

func init() {
	register("files", map[string]rpcFunc{
		"fs.roots":  fsRoots,
		"fs.list":   fsList,
		"fs.mkdir":  fsMkdir,
		"fs.delete": fsDelete,
		"fs.rename": fsRename,
		"fs.read":   fsReadText,
		"fs.write":  fsWriteText,
		"fs.chmod":  fsChmod,
	}, map[string]streamFunc{
		"file.read":  streamFileRead,
		"file.write": streamFileWrite,
	})
}

type pathParams struct {
	Path      string `json:"path"`
	To        string `json:"to"`
	Content   string `json:"content"`
	Mode      string `json:"mode"`
	Recursive bool   `json:"recursive"`
}

func parsePath(raw json.RawMessage) (pathParams, error) {
	var p pathParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	if p.Path == "" {
		return p, errors.New("path required")
	}
	p.Path = filepath.Clean(p.Path)
	return p, nil
}

type fileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime int64  `json:"mtime"`
	Link    bool   `json:"link,omitempty"`
}

func fsRoots(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	if runtime.GOOS != "windows" {
		home, _ := os.UserHomeDir()
		return map[string]any{"roots": []string{"/"}, "home": home}, nil
	}
	parts, _ := disk.Partitions(false)
	var roots []string
	for _, p := range parts {
		roots = append(roots, strings.TrimRight(p.Mountpoint, `\`)+`\`)
	}
	return map[string]any{"roots": roots, "home": `C:\`}, nil
}

func fsList(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(p.Path)
	if err != nil {
		return nil, err
	}
	out := make([]fileEntry, 0, len(ents))
	for _, e := range ents {
		fe := fileEntry{Name: e.Name(), Path: filepath.Join(p.Path, e.Name()), Dir: e.IsDir()}
		if info, err := e.Info(); err == nil {
			fe.Size, fe.Mode, fe.ModTime = info.Size(), info.Mode().String(), info.ModTime().Unix()
			if info.Mode()&fs.ModeSymlink != 0 {
				fe.Link = true
				if st, err := os.Stat(fe.Path); err == nil && st.IsDir() {
					fe.Dir = true
				}
			}
		}
		out = append(out, fe)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return map[string]any{"path": p.Path, "parent": filepath.Dir(p.Path), "entries": out}, nil
}

func fsMkdir(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, os.MkdirAll(p.Path, 0o755)
}

func fsDelete(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	if p.Path == "/" || (len(p.Path) <= 3 && strings.HasSuffix(p.Path, `:\`)) {
		return nil, errors.New("refusing to delete a filesystem root")
	}
	if p.Recursive {
		return map[string]bool{"ok": true}, os.RemoveAll(p.Path)
	}
	return map[string]bool{"ok": true}, os.Remove(p.Path)
}

func fsRename(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	if p.To == "" {
		return nil, errors.New("to required")
	}
	return map[string]bool{"ok": true}, os.Rename(p.Path, filepath.Clean(p.To))
}

func fsChmod(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	var m uint32
	if _, err := fmt.Sscanf(p.Mode, "%o", &m); err != nil {
		return nil, errors.New("mode must be octal, e.g. 0644")
	}
	return map[string]bool{"ok": true}, os.Chmod(p.Path, os.FileMode(m))
}

func fsReadText(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return nil, err
	}
	if st.Size() > 2<<20 {
		return nil, errors.New("file too large for the editor (>2 MB); download it instead")
	}
	b, err := os.ReadFile(p.Path)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": p.Path, "content": string(b), "size": st.Size()}, nil
}

func fsWriteText(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	p, err := parsePath(raw)
	if err != nil {
		return nil, err
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(p.Path); err == nil {
		mode = st.Mode().Perm()
	}
	return map[string]bool{"ok": true}, os.WriteFile(p.Path, []byte(p.Content), mode)
}

// frameWriter turns io.Writer calls into binary frames.
type frameWriter struct{ fc proto.FrameConn }

func (w frameWriter) Write(b []byte) (int, error) {
	if err := w.fc.WriteFrame(proto.FrameBinary, append([]byte(nil), b...)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func streamFileRead(ctx context.Context, a *Agent, raw json.RawMessage, fc proto.FrameConn) error {
	p, err := parsePath(raw)
	if err != nil {
		return err
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		f, err := os.Open(p.Path)
		if err != nil {
			return err
		}
		defer f.Close()
		fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]any{"name": filepath.Base(p.Path), "size": st.Size()}))
		buf := make([]byte, 256<<10)
		if _, err := io.CopyBuffer(frameWriter{fc}, f, buf); err != nil {
			return err
		}
		return fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]bool{"eof": true}))
	}
	// directory: stream a zip
	fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]any{"name": filepath.Base(p.Path) + ".zip", "size": -1}))
	zw := zip.NewWriter(frameWriter{fc})
	base := p.Path
	filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(base, path)
		info, err := d.Info()
		if err != nil {
			return nil
		}
		hdr, _ := zip.FileInfoHeader(info)
		hdr.Name = filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		io.Copy(w, f)
		f.Close()
		return nil
	})
	if err := zw.Close(); err != nil {
		return err
	}
	return fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]bool{"eof": true}))
}

func streamFileWrite(ctx context.Context, a *Agent, raw json.RawMessage, fc proto.FrameConn) error {
	p, err := parsePath(raw)
	if err != nil {
		return err
	}
	os.MkdirAll(filepath.Dir(p.Path), 0o755)
	tmp := p.Path + ".poskill-upload"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]bool{"ready": true}))
	var n int64
	for {
		t, d, err := fc.ReadFrame()
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
		if t == proto.FrameText {
			break // {"eof":true}
		}
		w, err := f.Write(d)
		n += int64(w)
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, p.Path); err != nil {
		os.Remove(tmp)
		return err
	}
	return fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]any{"ok": true, "size": n}))
}
