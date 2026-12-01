package secretbox

import (
	"crypto/sha256"
	"encoding/hex"

	shared "github.com/CarlSinclair/csuit-libs/secretbox"
)

func ring(secret string) (*shared.Keyring, error) {
	master := sha256.Sum256([]byte("tvt-secretbox-master:" + secret))
	sum := sha256.Sum256(master[:])
	id := hex.EncodeToString(sum[:4])
	return shared.New(id, map[string][]byte{id: master[:]})
}

func Seal(secret, label, plaintext string) (string, error) {
	r, err := ring(secret)
	if err != nil {
		return "", err
	}
	return r.Seal(label, plaintext)
}

func Open(secret, label, sealed string) (string, error) {
	r, err := ring(secret)
	if err != nil {
		return "", err
	}
	return r.Open(label, sealed)
}
