package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

// argon2id parameters. They are fixed here but encoded into each hash (PHC
// string) so they can be tuned later without breaking existing hashes.
const (
	argonTime    = 1
	argonMemory  = 64 * 1024 // 64 MiB
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16
)

// ErrInvalidHash is returned when a stored hash is not a well-formed argon2id
// PHC string.
var ErrInvalidHash = errors.New("invalid password hash")

// HashConcurrency bounds how many argon2id derivations run at once. Login and
// signup reach one before the caller has proven anything, so without a bound a
// burst of unauthenticated POSTs costs argonMemory per in-flight request and the
// process runs out of memory long before it runs out of CPU. Four slots is
// 256 MiB; work over the bound queues instead of being rejected, so a flood
// delays logins instead of denying them.
const HashConcurrency = 4

var hashSem = make(chan struct{}, HashConcurrency)

// deriveKey is the single choke point every argon2id call goes through.
func deriveKey(password, salt []byte, time, memory uint32, threads uint8, keyLen uint32) []byte {
	hashSem <- struct{}{}
	defer func() { <-hashSem }()
	return argon2.IDKey(password, salt, time, memory, threads, keyLen)
}

// Hash derives an argon2id hash of password and returns it as a PHC-format
// string ($argon2id$v=19$m=...,t=...,p=...$salt$hash) safe to store verbatim.
func Hash(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := deriveKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

var (
	decoyOnce sync.Once
	decoyHash string
)

// VerifyDecoy runs a full argon2id verification against a fixed internal hash and
// discards the result. Login calls it when the email is unknown so the request
// costs the same argon2 work as a wrong password against a real account;
// otherwise the timing difference (cheap store miss vs 64 MiB hash) lets an
// attacker enumerate valid accounts despite the uniform 401. The decoy uses the
// same parameters as Hash and is built once on first use.
func VerifyDecoy(password string) {
	decoyOnce.Do(func() {
		// A rand failure (essentially never) leaves the decoy empty; Verify then
		// returns early, but that path is unreachable in practice.
		decoyHash, _ = Hash("dagweave-login-decoy-never-a-real-password")
	})
	_, _ = Verify(decoyHash, password)
}

// Verify reports whether password matches the argon2id PHC-format hash. It
// returns ErrInvalidHash if the encoded hash is malformed. Comparison is
// constant-time.
func Verify(hash, password string) (bool, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, ErrInvalidHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return false, ErrInvalidHash
	}
	if version != argon2.Version {
		return false, ErrInvalidHash
	}
	var memory uint32
	var time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false, ErrInvalidHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, ErrInvalidHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil {
		return false, ErrInvalidHash
	}
	got := deriveKey([]byte(password), salt, time, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
