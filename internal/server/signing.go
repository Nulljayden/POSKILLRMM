package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
)

// Authenticode signing of Windows agents. Windows Smart App Control and
// SmartScreen only trust executables signed by a certificate chaining to a
// trusted CA (e.g. an OV/EV code-signing certificate, or Azure Trusted Signing).
//
//   RMM_SIGN_PFX / RMM_SIGN_PASSWORD   sign with a .pfx using osslsigncode
//   RMM_SIGN_TIMESTAMP                 RFC3161 timestamp URL (default DigiCert)
//   RMM_SIGN_COMMAND                   any command; {file} is replaced with the
//                                      path (e.g. jsign for Azure Trusted Signing)

// signingID identifies the signing configuration (part of the build cache key).
func (s *Server) signingID(osName string) string {
	if osName != "windows" {
		return ""
	}
	cmd, pfx := os.Getenv("RMM_SIGN_COMMAND"), os.Getenv("RMM_SIGN_PFX")
	if cmd == "" && pfx == "" {
		return ""
	}
	h := sha256.Sum256([]byte(cmd + "|" + pfx))
	return "signed-" + hex.EncodeToString(h[:4])
}

func (s *Server) signWindows(ctx context.Context, file string) error {
	if c := os.Getenv("RMM_SIGN_COMMAND"); c != "" {
		cmd := exec.CommandContext(ctx, "sh", "-c", strings.ReplaceAll(c, "{file}", "'"+strings.ReplaceAll(file, "'", "'\\''")+"'"))
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	ts := os.Getenv("RMM_SIGN_TIMESTAMP")
	if ts == "" {
		ts = "http://timestamp.digicert.com"
	}
	signed := file + ".signed"
	sign := func(withTS bool) error {
		args := []string{"sign", "-pkcs12", os.Getenv("RMM_SIGN_PFX"), "-pass", os.Getenv("RMM_SIGN_PASSWORD"),
			"-n", "PoskillRMM Agent", "-i", s.cfg.PublicURL, "-h", "sha256"}
		if withTS {
			args = append(args, "-ts", ts)
		}
		args = append(args, "-in", file, "-out", signed)
		os.Remove(signed)
		out, err := exec.CommandContext(ctx, "osslsigncode", args...).CombinedOutput()
		if err != nil {
			os.Remove(signed)
			return fmt.Errorf("osslsigncode: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	err := errors.New("timestamping disabled")
	if ts != "none" {
		err = sign(true)
	}
	if err != nil {
		// Timestamp server unreachable (osslsigncode can even crash): sign without
		// a timestamp - still valid, just only until the certificate expires.
		if ts != "none" {
			log.Printf("code signing with timestamp failed (%v); signing without timestamp", err)
		}
		if err := sign(false); err != nil {
			return err
		}
	}
	return os.Rename(signed, file)
}
