package utils

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func hasMultipleHardLinks(root *os.Root, name string, info os.FileInfo) (bool, error) {
	f, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !os.SameFile(info, opened) {
		return false, fmt.Errorf("output file changed during inspection")
	}
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &data); err != nil {
		return false, err
	}
	return data.NumberOfLinks > 1, nil
}
