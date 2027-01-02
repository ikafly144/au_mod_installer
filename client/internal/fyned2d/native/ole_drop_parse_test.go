package native

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSplitNulSeparatedStrings(t *testing.T) {
	assert.Nil(t, SplitNulSeparatedStrings(""))
	assert.Nil(t, SplitNulSeparatedStrings("\x00\x00"))
	assert.Equal(t, []string{`C:\a.aupack`}, SplitNulSeparatedStrings(`C:\a.aupack`))
	assert.Equal(
		t,
		[]string{`C:\Users\テスト\mod.aupack`, `D:\two.aupack`},
		SplitNulSeparatedStrings("C:\\Users\\テスト\\mod.aupack\x00\x00D:\\two.aupack\x00"),
	)
}
