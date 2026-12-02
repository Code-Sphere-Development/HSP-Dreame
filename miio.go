package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5" //nolint:gosec // miIO prescribes MD5 for key, IV and checksum; not a security choice of this plugin
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// The miIO binary protocol (UDP port 54321), as used by Xiaomi and Dreame
// devices on the local network:
//
//	offset size  field
//	0      2     magic 0x2131
//	2      2     total packet length (header + payload), big endian
//	4      4     unknown, zero
//	8      4     device ID
//	12     4     stamp (the device's seconds counter)
//	16     16    checksum: MD5(header[0:16] + token + payload); in the hello
//	             answer the token or zeros, in the hello request 0xFF
//	32     n     payload: AES-128-CBC (PKCS#7) of the JSON-RPC text
//
// key = MD5(token), iv = MD5(key + token).

const (
	miioPort      = 54321
	headerLen     = 32
	tokenLen      = 16
	maxPacketSize = 4096 // a MIoT answer to a batch of properties is far smaller
)

var errPacket = errors.New("invalid miIO packet")

// token is the 16 byte device token.
type token [tokenLen]byte

// parseToken reads the 32 hex characters of a token. The error never
// contains the text it was given.
func parseToken(s string) (token, error) {
	var t token
	s = strings.TrimSpace(s)
	if len(s) != 2*tokenLen {
		return t, errors.New("token must be 32 hexadecimal characters")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return t, errors.New("token must be 32 hexadecimal characters")
	}
	copy(t[:], b)
	return t, nil
}

// String never reveals the token: a token that ends up in a format verb
// (%v, %s, %+v) by mistake prints a placeholder.
func (token) String() string   { return "[token]" }
func (token) GoString() string { return "[token]" }

// keys derives key and IV from the token.
func (t token) keys() (key, iv [16]byte) {
	key = md5.Sum(t[:]) //nolint:gosec // see above
	buf := make([]byte, 0, 32)
	buf = append(buf, key[:]...)
	buf = append(buf, t[:]...)
	iv = md5.Sum(buf) //nolint:gosec // see above
	return key, iv
}

func (t token) encrypt(plain []byte) []byte {
	key, iv := t.keys()
	block, _ := aes.NewCipher(key[:]) // the key length is fixed: no error
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := append(append(make([]byte, 0, len(plain)+pad), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(data))
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(out, data)
	return out
}

func (t token) decrypt(enc []byte) ([]byte, error) {
	if len(enc) == 0 || len(enc)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("%w: payload is not a multiple of the block size", errPacket)
	}
	key, iv := t.keys()
	block, _ := aes.NewCipher(key[:])
	out := make([]byte, len(enc))
	cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(out, enc)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(out) {
		return nil, fmt.Errorf("%w: bad padding", errPacket)
	}
	for _, b := range out[len(out)-pad:] {
		if int(b) != pad {
			return nil, fmt.Errorf("%w: bad padding", errPacket)
		}
	}
	return out[:len(out)-pad], nil
}

// packet is a decoded miIO message.
type packet struct {
	deviceID uint32
	stamp    uint32
	payload  []byte // decrypted; empty for a hello
	hello    bool   // no payload: the answer to the hello handshake
}

// helloPacket is the handshake request: header only, every field after the
// length 0xFF.
func helloPacket() []byte {
	b := bytes.Repeat([]byte{0xFF}, headerLen)
	b[0], b[1] = 0x21, 0x31
	binary.BigEndian.PutUint16(b[2:], headerLen)
	return b
}

// encode builds the packet that carries payload to the device.
func encode(t token, deviceID, stamp uint32, payload []byte) []byte {
	enc := t.encrypt(payload)
	b := make([]byte, headerLen, headerLen+len(enc))
	b[0], b[1] = 0x21, 0x31
	binary.BigEndian.PutUint16(b[2:], uint16(headerLen+len(enc)))
	binary.BigEndian.PutUint32(b[8:], deviceID)
	binary.BigEndian.PutUint32(b[12:], stamp)
	sum := checksum(t, b[:16], enc)
	copy(b[16:], sum[:])
	return append(b, enc...)
}

func checksum(t token, header, enc []byte) [16]byte {
	h := md5.New() //nolint:gosec // see above
	h.Write(header)
	h.Write(t[:])
	h.Write(enc)
	var out [16]byte
	copy(out[:], h.Sum(nil))
	return out
}

// decode parses and verifies a datagram: magic, length, checksum and (for a
// message with payload) decryption. A packet of exactly 32 bytes is the
// hello answer; its checksum field is not verified (the device sends zeros
// or its token there).
func decode(t token, b []byte) (packet, error) {
	if len(b) < headerLen || b[0] != 0x21 || b[1] != 0x31 {
		return packet{}, fmt.Errorf("%w: header", errPacket)
	}
	if int(binary.BigEndian.Uint16(b[2:])) != len(b) {
		return packet{}, fmt.Errorf("%w: length", errPacket)
	}
	p := packet{deviceID: binary.BigEndian.Uint32(b[8:]), stamp: binary.BigEndian.Uint32(b[12:])}
	if len(b) == headerLen {
		p.hello = true
		return p, nil
	}
	enc := b[headerLen:]
	want := checksum(t, b[:16], enc)
	if subtle.ConstantTimeCompare(want[:], b[16:headerLen]) != 1 {
		return packet{}, fmt.Errorf("%w: checksum (wrong token?)", errPacket)
	}
	plain, err := t.decrypt(enc)
	if err != nil {
		return packet{}, err
	}
	// The device ends its JSON with NUL bytes (some firmware appends junk
	// after the first NUL): the JSON text ends at the first NUL.
	if i := bytes.IndexByte(plain, 0); i >= 0 {
		plain = plain[:i]
	}
	p.payload = plain
	return p, nil
}
