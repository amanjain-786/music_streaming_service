package auth

import (
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Passwords are stored as bcrypt hashes, never as text.
//
// bcrypt is *deliberately slow* (cost 12 ≈ a quarter of a second per hash)
// and salts every hash with random bytes. If the database leaked, an attacker
// couldn't use a precomputed table, and would have to spend that quarter
// second on every guess for every user, instead of billions of guesses per
// second against a plain SHA-256.

// bcryptCost is a variable only so tests can lower it; never change it in production code.
var bcryptCost = 12

const (
	minPasswordLength = 8
	maxPasswordBytes  = 72 // bcrypt ignores anything past 72 bytes
)

// ErrWrongPassword is returned when a password doesn't match its hash.
var ErrWrongPassword = errors.New("wrong password")

// HashPassword checks the password policy and returns a bcrypt hash.
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	return hashWithoutPolicy(password)
}

// HashImportedPassword hashes a password from the old users.txt without the
// length policy, so existing short passwords keep working until changed.
func HashImportedPassword(password string) (string, error) {
	if len(password) > maxPasswordBytes {
		return "", fmt.Errorf("password must be at most %d bytes", maxPasswordBytes)
	}
	return hashWithoutPolicy(password)
}

func hashWithoutPolicy(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(hash), err
}

// CheckPassword compares a password with a stored hash.
func CheckPassword(hash, password string) error {
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return ErrWrongPassword
	}
	return nil
}

// ValidatePassword enforces the password policy.
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < minPasswordLength {
		return fmt.Errorf("password must be at least %d characters", minPasswordLength)
	}
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("password must be at most %d bytes", maxPasswordBytes)
	}
	return nil
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

// ValidateUsername allows 3-32 letters, digits, dot, dash and underscore.
func ValidateUsername(username string) error {
	if !usernamePattern.MatchString(username) {
		return errors.New("username must be 3-32 characters: letters, digits, '.', '-' or '_'")
	}
	return nil
}

// dummyHash is checked when a username doesn't exist, so a login attempt for
// an unknown user takes as long as one for a real user. Without it, the
// response time would reveal which usernames exist.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("not-a-real-password"), bcryptCost)

// UseFastHashingForTests lowers the bcrypt cost so test suites that create
// many users stay fast. The dummy hash is remade too, so logins for unknown
// usernames are as fast as real ones, as in production. Call it only from tests.
func UseFastHashingForTests() {
	bcryptCost = bcrypt.MinCost
	dummyHash, _ = bcrypt.GenerateFromPassword([]byte("not-a-real-password"), bcryptCost)
}
