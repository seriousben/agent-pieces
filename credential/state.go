package credential

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
)

// Digest hashes one credential's two files: the plaintext policy, and the
// ciphertext value. A missing file hashes as missing, so creating
// or deleting one moves the digest. It reads no plaintext and decrypts nothing: a
// digest is not a value.
func Digest(dir, name string) string {
	sum := sha256.New()
	for _, ext := range []string{".yaml", ".age"} {
		_, _ = io.WriteString(sum, ext+"\x00")
		//nolint:gosec // G304: reads the configured credentials directory.
		file, err := os.Open(filepath.Join(dir, name+ext))
		if err != nil {
			_, _ = io.WriteString(sum, "<missing>")
			continue
		}
		_, _ = io.Copy(sum, file)
		_ = file.Close()
		_, _ = sum.Write([]byte{0})
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// DirectoryDigest hashes every credential in dir, by name and by Digest, so an
// added, removed, or changed credential moves it; a file that is not a
// credential, such as an OAuth token, does not. Two runs over the same directory agree,
// which is what lets one process name the credentials another one loaded.
func DirectoryDigest(dir string) (string, error) {
	names, err := Names(dir)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	for _, name := range names {
		_, _ = io.WriteString(sum, name+"\x00"+Digest(dir, name)+"\x00")
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
