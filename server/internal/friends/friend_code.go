package friends

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	friendCodeLength  = 8
)

var crockfordLen = big.NewInt(int64(len(crockfordAlphabet)))

// GenerateFriendCode creates a random 8-character Crockford Base32 friend code (40 bits).
func GenerateFriendCode() (string, error) {
	var b strings.Builder
	b.Grow(friendCodeLength)
	for range friendCodeLength {
		n, err := rand.Int(rand.Reader, crockfordLen)
		if err != nil {
			return "", fmt.Errorf("generate friend code: %w", err)
		}
		b.WriteByte(crockfordAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// NormalizeFriendCode strips whitespace/hyphens, uppercases, applies Crockford ambiguous-char
// folding (I/L -> 1, O -> 0), and validates length and character set.
func NormalizeFriendCode(raw string) (string, error) {
	cleaned := strings.ToUpper(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(friendCodeLength)
	for i := range len(cleaned) {
		ch := cleaned[i]
		if ch == '-' || ch == ' ' || ch == '\t' {
			continue
		}
		switch ch {
		case 'I', 'L':
			ch = '1'
		case 'O':
			ch = '0'
		}
		if strings.IndexByte(crockfordAlphabet, ch) < 0 {
			return "", fmt.Errorf("%w: invalid friend code character", ErrInvalidInput)
		}
		b.WriteByte(ch)
	}
	out := b.String()
	if len(out) != friendCodeLength {
		return "", fmt.Errorf("%w: friend code must be 8 characters", ErrInvalidInput)
	}
	return out, nil
}

// FormatFriendCode renders a canonical 8-character friend code as XXXX-XXXX.
func FormatFriendCode(canonical string) string {
	if len(canonical) != friendCodeLength {
		return canonical
	}
	return canonical[:4] + "-" + canonical[4:]
}

// IsValidAvatarPreset reports whether preset is a supported Among Us crewmate color preset.
func IsValidAvatarPreset(preset string) bool {
	return slices.Contains(rest.ValidAvatarPresets, preset)
}

func canonicalPair(a, b string) (low, high string) {
	if a < b {
		return a, b
	}
	return b, a
}
