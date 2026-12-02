package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

// Vector computed independently of this code: MD5 and AES-128-CBC by Python's
// hashlib and the openssl command line, token 00112233445566778899aabbccddeeff,
// device ID 01234567, stamp 300, payload {"id":1,"method":"miIO.info","params":[]}
// plus the NUL byte miIO appends.
const (
	vecKey    = "6e8311168ee16d6aa1aa48c64145003c"
	vecIV     = "6f434fa9acd75da73e5fb999f641cda2"
	vecPacket = "2131005000000000012345670000012c6ab737ed61e711b27eaaa9c184b0977aa5516ec6151955dc2bb2d43e7c84c18352a39a7f22fd2903d282a5783c6d56acd8b5de0116c0ebf35983dd023f849c97"
	vecJSON   = `{"id":1,"method":"miIO.info","params":[]}`
)

func TestKeyAndIVDerivation(t *testing.T) {
	key, iv := testToken(t).keys()
	if hex.EncodeToString(key[:]) != vecKey || hex.EncodeToString(iv[:]) != vecIV {
		t.Fatalf("key %x iv %x", key, iv)
	}
}

func TestEncodeMatchesIndependentVector(t *testing.T) {
	got := encode(testToken(t), 0x01234567, 300, append([]byte(vecJSON), 0))
	if hex.EncodeToString(got) != vecPacket {
		t.Fatalf("packet\n got %x\nwant %s", got, vecPacket)
	}
}

func TestDecodeIndependentVector(t *testing.T) {
	b, _ := hex.DecodeString(vecPacket)
	p, err := decode(testToken(t), b)
	if err != nil {
		t.Fatal(err)
	}
	if p.deviceID != 0x01234567 || p.stamp != 300 || p.hello || string(p.payload) != vecJSON {
		t.Fatalf("decoded %+v %q", p, p.payload)
	}
}

func TestHelloPacketIsThe32ByteRequest(t *testing.T) {
	want := "21310020" + strings.Repeat("ff", 28)
	if got := hex.EncodeToString(helloPacket()); got != want {
		t.Fatalf("hello %s, want %s", got, want)
	}
}

func TestDecodeHelloAnswer(t *testing.T) {
	b := make([]byte, headerLen)
	b[0], b[1], b[3] = 0x21, 0x31, headerLen
	copy(b[8:], []byte{0x01, 0x23, 0x45, 0x67, 0, 0, 0x03, 0xe8})
	p, err := decode(testToken(t), b)
	if err != nil || !p.hello || p.deviceID != 0x01234567 || p.stamp != 1000 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestEncryptRoundTripAllLengths(t *testing.T) {
	tok := testToken(t)
	for n := 0; n <= 70; n++ {
		plain := bytes.Repeat([]byte{'x'}, n)
		enc := tok.encrypt(plain)
		if len(enc)%16 != 0 || len(enc) <= n {
			t.Fatalf("len %d -> %d", n, len(enc))
		}
		got, err := tok.decrypt(enc)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("round trip of %d bytes: %q %v", n, got, err)
		}
	}
}

func TestDecodeRejectsDamage(t *testing.T) {
	good, _ := hex.DecodeString(vecPacket)
	tok := testToken(t)
	flip := func(i int) []byte {
		b := append([]byte(nil), good...)
		b[i] ^= 0x01
		return b
	}
	otherTok, _ := parseToken(strings.Repeat("ab", 16))
	cases := map[string]struct {
		pkt []byte
		tok token
	}{
		"payload bit flipped":  {flip(len(good) - 1), tok},
		"checksum bit flipped": {flip(20), tok},
		"stamp changed":        {flip(14), tok}, // the stamp is part of the checksum
		"wrong token":          {good, otherTok},
		"truncated":            {good[:len(good)-16], tok},
		"too short":            {good[:10], tok},
		"bad magic":            {flip(0), tok},
		"length field wrong":   {flip(3), tok},
		"extra byte":           {append(append([]byte(nil), good...), 0), tok},
	}
	for name, c := range cases {
		if _, err := decode(c.tok, c.pkt); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDecryptRejectsBadPadding(t *testing.T) {
	tok := testToken(t)
	// A block whose decryption does not end in valid PKCS#7 padding.
	enc := tok.encrypt([]byte("abc"))
	enc[len(enc)-1] ^= 0xff
	if _, err := tok.decrypt(enc); err == nil {
		t.Error("garbage accepted")
	}
	if _, err := tok.decrypt(nil); err == nil {
		t.Error("empty payload accepted")
	}
	if _, err := tok.decrypt(make([]byte, 15)); err == nil {
		t.Error("partial block accepted")
	}
}

func TestDecodeCutsJSONAtNUL(t *testing.T) {
	tok := testToken(t)
	pkt := encode(tok, 1, 2, []byte("{\"id\":2}\x00junk"))
	p, err := decode(tok, pkt)
	if err != nil || string(p.payload) != `{"id":2}` {
		t.Fatalf("%q %v", p.payload, err)
	}
}

func TestParseToken(t *testing.T) {
	for _, bad := range []string{"", "abc", strings.Repeat("g", 32), strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("a", 96)} {
		_, err := parseToken(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
		} else if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("error contains the token text: %v", err)
		}
	}
	for _, good := range []string{testTokenHex, strings.ToUpper(testTokenHex), "  " + testTokenHex + "\n"} {
		if _, err := parseToken(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}

func TestTokenNeverPrints(t *testing.T) {
	tok := testToken(t)
	for _, f := range []string{"%v", "%s", "%+v", "%#v", "%x"} {
		out := fmt.Sprintf(f, tok)
		if strings.Contains(out, testTokenHex) || strings.Contains(out, "00112233") {
			t.Errorf("%s prints the token: %s", f, out)
		}
	}
	out := fmt.Sprintf("%+v", config{Name: "x", Host: "h", Token: tok})
	if strings.Contains(out, "00112233") {
		t.Errorf("config prints the token: %s", out)
	}
}
