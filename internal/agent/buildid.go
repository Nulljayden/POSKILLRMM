package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// selfBuildID is a short hash of the running agent binary, reported to the
// server so you can see whether an update actually replaced the binary.
var selfBuildID = func() string {
	exe, err := os.Executable()
	if err != nil {
		return "dev"
	}
	f, err := os.Open(exe)
	if err != nil {
		return "dev"
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))[:8]
}()
