package auth

import (
	"bufio"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrNoAccounts means the credentials file exists but lists no users.
var ErrNoAccounts = errors.New("no accounts configured")

// CheckCredentials reports whether username/password match a line in the
// credentials file. The file is read on every call so edits apply without a
// restart. A non-nil error means the file itself is missing or malformed.
func CheckCredentials(path, username, password string) (bool, error) {
	if username == "" || password == "" {
		return false, nil
	}

	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	lineNumber := 0
	accountCount := 0
	matched := false
	for scanner.Scan() {
		lineNumber++
		// Only leading whitespace is trimmed: a password may end with a space.
		line := strings.TrimLeft(strings.TrimSuffix(scanner.Text(), "\r"), " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		separator := strings.IndexAny(line, " \t")
		if separator <= 0 {
			return false, fmt.Errorf("invalid entry on line %d; expected username followed by a password", lineNumber)
		}
		storedUsername := line[:separator]
		storedPassword := strings.TrimLeft(line[separator:], " \t")
		if storedPassword == "" {
			return false, fmt.Errorf("invalid entry on line %d; expected username followed by a password", lineNumber)
		}
		accountCount++
		// ConstantTimeCompare takes the same time whether the first or the last
		// byte differs, so response timing doesn't leak how close a guess was.
		if storedUsername == username && subtle.ConstantTimeCompare([]byte(storedPassword), []byte(password)) == 1 {
			matched = true
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	if accountCount == 0 {
		return false, ErrNoAccounts
	}
	return matched, nil
}
