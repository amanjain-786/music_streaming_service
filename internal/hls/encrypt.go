package hls

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
)

// HLS "METHOD=AES-128" means: AES with a 128-bit key, in CBC mode, with
// PKCS#7 padding, applied to the whole chunk file. When the playlist gives
// no IV, the player uses the chunk's media sequence number as the IV, written
// as a 16-byte big-endian number. These two functions are exactly that.

// KeySize is the length of an AES-128 key in bytes.
const KeySize = 16

// SequenceIV is the IV a player uses for chunk number seq when the playlist
// has no IV attribute: seq as a 128-bit big-endian integer.
func SequenceIV(seq uint64) []byte {
	iv := make([]byte, aes.BlockSize)
	binary.BigEndian.PutUint64(iv[8:], seq)
	return iv
}

// EncryptChunk encrypts one chunk the way an HLS player expects to decrypt it.
func EncryptChunk(key []byte, seq uint64, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	// PKCS#7: CBC works on whole 16-byte blocks, so pad with n bytes of
	// value n (1..16). A full block of padding is added when the data is
	// already a multiple of 16, so the padding can always be removed.
	n := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(n)}, n)...)

	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, SequenceIV(seq)).CryptBlocks(out, padded)
	return out, nil
}

// DecryptChunk reverses EncryptChunk. The server never needs it (the
// browser decrypts); it's here for tests and to show both halves.
func DecryptChunk(key []byte, seq uint64, encrypted []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(encrypted) == 0 || len(encrypted)%aes.BlockSize != 0 {
		return nil, errors.New("encrypted chunk is not a whole number of AES blocks")
	}
	plain := make([]byte, len(encrypted))
	cipher.NewCBCDecrypter(block, SequenceIV(seq)).CryptBlocks(plain, encrypted)
	n := int(plain[len(plain)-1])
	if n == 0 || n > aes.BlockSize || !bytes.Equal(plain[len(plain)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
		return nil, errors.New("bad padding: wrong key or IV")
	}
	return plain[:len(plain)-n], nil
}
