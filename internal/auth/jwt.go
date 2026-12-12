package auth

// A minimal JWT (JSON Web Token, RFC 7519) implementation, HS256 only.
//
// A JWT is three base64url parts joined by dots:
//
//	header.payload.signature
//	{"alg":"HS256","typ":"JWT"} . {"sub":"42","exp":1700000000,...} . HMAC-SHA256(secret, header.payload)
//
// Anyone can *read* the payload (it's only encoded, not encrypted), but
// nobody without the secret can *change* it: altering one byte changes the
// signature they'd need to produce. So the server can trust what's inside
// without looking anything up. That's what makes it "stateless".
//
// Why hand-written instead of a library? It's ~80 lines, has no options to
// misconfigure, and makes the format explicit. The one rule that matters:
// the algorithm is fixed by the server, never taken from the token's header,
// which closes the famous "alg: none" and algorithm-confusion attacks.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	// ErrInvalidToken means the token is malformed or its signature is wrong.
	ErrInvalidToken = errors.New("invalid token")
	// ErrExpiredToken means the token was valid but its time is up.
	ErrExpiredToken = errors.New("token expired")
)

// Claims is the payload of an access token.
type Claims struct {
	Subject   string `json:"sub"`  // user ID
	Name      string `json:"name"` // username (for display and logs)
	Role      string `json:"role"` // role when issued (the live role is checked separately)
	Version   int64  `json:"ver"`  // user's token_version when issued
	IssuedAt  int64  `json:"iat"`  // unix seconds
	ExpiresAt int64  `json:"exp"`  // unix seconds
}

var b64 = base64.RawURLEncoding

// the only header we ever produce or accept
var jwtHeader = b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

// SignJWT creates a signed token for the claims.
func SignJWT(secret []byte, claims Claims) (string, error) {
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := jwtHeader + "." + b64.EncodeToString(payload)
	return unsigned + "." + b64.EncodeToString(sign(secret, unsigned)), nil
}

// VerifyJWT checks the signature and expiry and returns the claims.
func VerifyJWT(secret []byte, token string, now time.Time) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != jwtHeader {
		// Our header is fixed, so anything else (including "alg":"none") is
		// rejected before we even look at the signature.
		return Claims{}, ErrInvalidToken
	}
	signature, err := b64.DecodeString(parts[2])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	// hmac.Equal compares in constant time, so timing doesn't reveal how
	// many leading bytes of a forged signature were right.
	if !hmac.Equal(signature, sign(secret, parts[0]+"."+parts[1])) {
		return Claims{}, ErrInvalidToken
	}

	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Claims{}, ErrInvalidToken
	}
	if claims.Subject == "" || claims.ExpiresAt == 0 {
		return Claims{}, ErrInvalidToken
	}
	if now.Unix() >= claims.ExpiresAt {
		return Claims{}, ErrExpiredToken
	}
	return claims, nil
}

func sign(secret []byte, data string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}
