package archive

import (
	"hash/crc32"
	"io"
)

// ZipCrypto, the zip format's first encryption ("traditional PKWARE"):
// read only. It is weak (known-plaintext attacks recover the keys), so
// Hearth never writes it; it is read because older tools and Windows'
// own "compressed folder" before AES made archives with it.
//
// Three 32-bit keys start from fixed values and are stirred by every
// plain byte; each byte is XORed with a byte derived from the third key.
// The data begins with 12 encrypted bytes whose last one must equal a
// check byte (the CRC's or the time's high byte): the password check,
// which a wrong password passes once in 256 (the CRC at the end catches
// those).

type zipKeys [3]uint32

func newZipKeys(password string) *zipKeys {
	k := &zipKeys{0x12345678, 0x23456789, 0x34567890}
	for i := 0; i < len(password); i++ {
		k.update(password[i])
	}
	return k
}

func (k *zipKeys) update(b byte) {
	k[0] = crc32.IEEETable[byte(k[0])^b] ^ (k[0] >> 8)
	k[1] = (k[1]+(k[0]&0xff))*134775813 + 1
	k[2] = crc32.IEEETable[byte(k[2])^byte(k[1]>>24)] ^ (k[2] >> 8)
}

func (k *zipKeys) decrypt(p []byte) {
	for i, c := range p {
		t := k[2] | 2
		p[i] = c ^ byte((t*(t^1))>>8)
		k.update(p[i])
	}
}

// zipCryptoReader decrypts an entry's data after its 12-byte header.
type zipCryptoReader struct {
	r    io.Reader
	keys *zipKeys
}

func newZipCryptoReader(raw io.Reader, password string, verify byte) (io.Reader, error) {
	keys := newZipKeys(password)
	var head [12]byte
	if _, err := io.ReadFull(raw, head[:]); err != nil {
		return nil, ErrDamaged
	}
	keys.decrypt(head[:])
	if head[11] != verify {
		return nil, ErrWrongPassword
	}
	return &zipCryptoReader{r: raw, keys: keys}, nil
}

func (z *zipCryptoReader) Read(p []byte) (int, error) {
	n, err := z.r.Read(p)
	z.keys.decrypt(p[:n])
	return n, err
}
