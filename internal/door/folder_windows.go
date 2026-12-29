package door

import "io/fs"

// private trusts the folders of the user, as package link does.
func private(string, fs.FileInfo) error { return nil }

func unwritten(string, fs.FileInfo) error { return nil }
