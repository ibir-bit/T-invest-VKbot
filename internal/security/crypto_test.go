package security

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEncryptDecrypt(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "12345678901234567890123456789012")
	encryptionKey := os.Getenv("ENCRYPTION_KEY")
	original := "super_secret_token"

	encrypted, err := Encrypt(original, encryptionKey)
	require.NoError(t, err)

	decrypted, err := Decrypt(encrypted, encryptionKey)
	require.NoError(t, err)

	require.Equal(t, original, decrypted)
}
