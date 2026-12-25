package uicommon

import (
	"fyne.io/fyne/v2/lang"

	"github.com/ikafly144/au_mod_installer/v2/client/platform/explorer"
)

func (s *State) ExplorerOpenFile(fileType, ext string) (string, error) {
	title := lang.LocalizeKey("common.select_file", "Select {{.FileType}}", map[string]any{"FileType": fileType})
	return explorer.OpenFile(nativeWindowHWND(s.Window), title, fileType, ext)
}

func (s *State) ExplorerSaveFile(fileType, ext, defaultFileName string) (string, error) {
	title := lang.LocalizeKey("common.save_file", "Save {{.FileType}}", map[string]any{"FileType": fileType})
	return explorer.SaveFile(nativeWindowHWND(s.Window), title, fileType, ext, defaultFileName)
}

func (s *State) ExplorerOpenFolder(path string) error {
	return explorer.OpenFolder(path)
}
