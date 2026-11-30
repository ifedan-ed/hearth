package e2ee

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// An envelope the Rust core signed (crypt/vectors/metadata.json) passes
// the server's check, and fails it for any other folder, counter or
// signer.
func TestRustEnvelope(t *testing.T) {
	raw, err := os.ReadFile("../../crypt/vectors/metadata.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct {
			Envelope     string `json:"envelope"`
			SignerPublic string `json:"signerPublic"`
			Folder       string `json:"folder"`
			Counter      int64  `json:"counter"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Vectors) == 0 {
		t.Fatalf("vectors: %v", err)
	}
	for _, v := range file.Vectors {
		pub, err := base64.StdEncoding.DecodeString(v.SignerPublic)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := Fingerprint(pub); !ok {
			t.Fatal("the core's public bundle is not the shape the server expects")
		}
		folder, _ := strconv.ParseInt(v.Folder, 10, 64)
		env := []byte(v.Envelope)
		if !CheckEnvelope(env, folder, v.Counter, [][]byte{pub}) {
			t.Fatal("the core's envelope does not verify on the server")
		}
		if CheckEnvelope(env, folder+1, v.Counter, [][]byte{pub}) || CheckEnvelope(env, folder, v.Counter+1, [][]byte{pub}) {
			t.Fatal("accepted for another folder or counter")
		}
		other := append([]byte(nil), pub...)
		other[len(other)-1] ^= 1
		if CheckEnvelope(env, folder, v.Counter, [][]byte{other}) {
			t.Fatal("accepted with another signer")
		}
	}
}
