package auth

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// Credential is one "username password" line from the old users.txt.
type Credential struct {
	Username string
	Password string
}

// ReadCredentialsFile parses the old plain-text users.txt, used only by the
// one-time `import-users` command. Format: one "username password" per line,
// separated by spaces or a tab; blank lines and # comments are skipped.
func ReadCredentialsFile(path string) ([]Credential, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var out []Credential
	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		// Only leading whitespace is trimmed: a password may end with a space.
		line := strings.TrimLeft(strings.TrimSuffix(scanner.Text(), "\r"), " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		separator := strings.IndexAny(line, " \t")
		if separator <= 0 {
			return nil, fmt.Errorf("line %d: expected username followed by a password", lineNumber)
		}
		password := strings.TrimLeft(line[separator:], " \t")
		if password == "" {
			return nil, fmt.Errorf("line %d: expected username followed by a password", lineNumber)
		}
		out = append(out, Credential{Username: line[:separator], Password: password})
	}
	return out, scanner.Err()
}
