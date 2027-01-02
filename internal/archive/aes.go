package archive

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"hash"
	"io"
)

// WinZip AES (the "AE-1" and "AE-2" formats, method 99), which 7-Zip,
// WinZip, WinRAR, Keka and Windows 11 23H2 and later read. Per entry:
//
//	salt (8, 12 or 16 bytes) | password check (2) | data | MAC (10)
//
// The keys come from PBKDF2-HMAC-SHA1 over the password and salt, 1,000
// rounds: the AES key, the MAC key and the 2-byte check, in that order.
// The data is the compressed entry in AES's counter mode, with a 16-byte
// little-endian counter starting at 1 (not Go's big-endian cipher.NewCTR),
// and the MAC is HMAC-SHA1 over the encrypted data, cut to 10 bytes. The
// 0x9901 extra field says which strength and the real compression method.
//
// Hearth writes AE-2 with AES-256: AE-2 leaves the CRC at 0, so the CRC of
// a small file cannot be used to guess what it holds; the MAC checks the
// bytes instead.

const (
	aesRounds   = 1000
	aesMACLen   = 10
	aesExtraID  = 0x9901
	aes256      = 3 // the extra field's strength for AES-256
	aesVerifier = 2
)

// aesInfo is the 0x9901 extra field.
type aesInfo struct {
	version  uint16 // 1: AE-1 (CRC kept), 2: AE-2
	strength byte   // 1, 2, 3: AES-128, -192, -256
	method   uint16 // the compression under the encryption
}

// aesExtra finds and reads the 0x9901 field among an entry's extras.
func aesExtra(extra []byte) (aesInfo, bool) {
	for len(extra) >= 4 {
		id, n := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if len(extra) < 4+n {
			return aesInfo{}, false
		}
		if id == aesExtraID && n >= 7 && extra[6] == 'A' && extra[7] == 'E' {
			a := aesInfo{version: binary.LittleEndian.Uint16(extra[4:]), strength: extra[8], method: binary.LittleEndian.Uint16(extra[9:])}
			return a, a.strength >= 1 && a.strength <= 3 && (a.version == 1 || a.version == 2)
		}
		extra = extra[4+n:]
	}
	return aesInfo{}, false
}

// aesField is the 0x9901 extra field Hearth writes: AE-2, AES-256 and the
// method beneath.
func aesField(method uint16) []byte {
	b := make([]byte, 11)
	binary.LittleEndian.PutUint16(b, aesExtraID)
	binary.LittleEndian.PutUint16(b[2:], 7)
	binary.LittleEndian.PutUint16(b[4:], 2)
	b[6], b[7], b[8] = 'A', 'E', aes256
	binary.LittleEndian.PutUint16(b[9:], method)
	return b
}

// aesKeys derives the cipher, the MAC and the check from a password and
// salt for a strength (1 to 3).
func aesKeys(password string, salt []byte, strength byte) (cipher.Block, hash.Hash, []byte, error) {
	n := 8 + 8*int(strength) // 16, 24, 32
	k, err := pbkdf2.Key(sha1.New, password, salt, aesRounds, 2*n+aesVerifier)
	if err != nil {
		return nil, nil, nil, err
	}
	block, err := aes.NewCipher(k[:n])
	if err != nil {
		return nil, nil, nil, err
	}
	return block, hmac.New(sha1.New, k[n:2*n]), k[2*n:], nil
}

// ctrLE is AES's counter mode with WinZip's little-endian counter. The
// key stream is made 16 blocks at a time and laid over the data with
// subtle.XORBytes, so a large entry costs about what Go's own CTR does.
type ctrLE struct {
	block   cipher.Block
	counter [aes.BlockSize]byte
	stream  [16 * aes.BlockSize]byte
	used    int
}

func newCTRLE(b cipher.Block) *ctrLE {
	c := &ctrLE{block: b}
	c.used = len(c.stream)
	c.counter[0] = 1
	return c
}

// refill makes the next blocks of key stream.
func (c *ctrLE) refill() {
	for i := 0; i < len(c.stream); i += aes.BlockSize {
		c.block.Encrypt(c.stream[i:i+aes.BlockSize], c.counter[:])
		for j := range c.counter {
			c.counter[j]++
			if c.counter[j] != 0 {
				break
			}
		}
	}
	c.used = 0
}

// xor encrypts or decrypts p in place.
func (c *ctrLE) xor(p []byte) {
	for len(p) > 0 {
		if c.used == len(c.stream) {
			c.refill()
		}
		n := subtle.XORBytes(p, p, c.stream[c.used:])
		c.used += n
		p = p[n:]
	}
}

// aesReader decrypts one entry's data, checking the MAC at its end.
type aesReader struct {
	r   io.Reader // the data, limited to its length
	raw io.Reader // the entry's raw bytes, for the MAC after the data
	ctr *ctrLE
	mac hash.Hash
	end error // what the end was: io.EOF, or ErrDamaged when the MAC differs
}

// newAESReader reads an entry's raw bytes (compressed: all of them,
// salt to MAC); a wrong password is refused here by the 2-byte check,
// before any data.
func newAESReader(raw io.Reader, compressed int64, password string, strength byte) (io.Reader, error) {
	saltLen := 4 + 4*int(strength)
	data := compressed - int64(saltLen) - aesVerifier - aesMACLen
	if data < 0 {
		return nil, ErrDamaged
	}
	head := make([]byte, saltLen+aesVerifier)
	if _, err := io.ReadFull(raw, head); err != nil {
		return nil, ErrDamaged
	}
	block, mac, check, err := aesKeys(password, head[:saltLen], strength)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(check, head[saltLen:]) != 1 {
		return nil, ErrWrongPassword
	}
	return &aesReader{r: io.LimitReader(raw, data), raw: raw, ctr: newCTRLE(block), mac: mac}, nil
}

func (a *aesReader) Read(p []byte) (int, error) {
	if a.end != nil {
		return 0, a.end
	}
	n, err := a.r.Read(p)
	a.mac.Write(p[:n])
	a.ctr.xor(p[:n])
	if err == io.EOF {
		// The check passed (1 in 65,536 wrong passwords do): a MAC that
		// does not match is damage or, rarely, that.
		var got [aesMACLen]byte
		if _, e := io.ReadFull(a.raw, got[:]); e != nil || !hmac.Equal(got[:], a.mac.Sum(nil)[:aesMACLen]) {
			err = ErrDamaged
		}
		a.end = err
	}
	return n, err
}

// aesWriter encrypts one entry: the salt and check first, the MAC on
// Close. n counts every byte written, for the entry's compressed size.
type aesWriter struct {
	w   io.Writer
	ctr *ctrLE
	mac hash.Hash
	buf []byte
	n   int64
}

// newAESWriter starts an AES-256 entry with a fresh random salt.
func newAESWriter(w io.Writer, password string) (*aesWriter, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	block, mac, check, err := aesKeys(password, salt, aes256)
	if err != nil {
		return nil, err
	}
	a := &aesWriter{w: w, ctr: newCTRLE(block), mac: mac, buf: make([]byte, 32<<10)}
	if err := a.raw(append(salt, check...)); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *aesWriter) raw(p []byte) error {
	n, err := a.w.Write(p)
	a.n += int64(n)
	return err
}

func (a *aesWriter) Write(p []byte) (int, error) {
	done := 0
	for len(p) > 0 {
		c := copy(a.buf, p)
		a.ctr.xor(a.buf[:c])
		a.mac.Write(a.buf[:c])
		if err := a.raw(a.buf[:c]); err != nil {
			return done, err
		}
		done += c
		p = p[c:]
	}
	return done, nil
}

// Close writes the MAC.
func (a *aesWriter) Close() error {
	return a.raw(a.mac.Sum(nil)[:aesMACLen])
}
