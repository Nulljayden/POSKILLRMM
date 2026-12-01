package server

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"path/filepath"

	"golang.org/x/crypto/bcrypt"
)

// ResetPassword sets a new password for a local user (creating it as a
// superadmin if it does not exist), clears its 2FA and signs out its sessions.
// If password is empty a random one is generated. Returns the password.
func ResetPassword(cfg *Config, username, password string) (string, error) {
	db, err := openDB(filepath.Join(cfg.DataDir, "rmm.db"))
	if err != nil {
		return "", err
	}
	defer db.Close()
	if password == "" {
		b := make([]byte, 12)
		rand.Read(b)
		password = base64.RawURLEncoding.EncodeToString(b)
	}
	h, _ := bcrypt.GenerateFromPassword([]byte(password), 12)
	res, err := db.Exec(`UPDATE users SET password_hash=?, totp_secret='', disabled=0 WHERE username=?`, string(h), username)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := db.Exec(`INSERT INTO users(username,display_name,password_hash,is_superadmin,created_at) VALUES(?,?,?,1,?)`, username, username, string(h), now()); err != nil {
			return "", fmt.Errorf("create user: %w", err)
		}
	}
	db.Exec(`DELETE FROM sessions WHERE user_id=(SELECT id FROM users WHERE username=?)`, username)
	return password, nil
}
