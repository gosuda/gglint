package errdrop

import "errdrop/dep"

func persistImportedCopy(w dep.Copy) error {
	w.Save() // want "the error of w.Save is dropped"
	return nil
}

func persistImportedShared(w dep.Shared) error {
	w.Save()
	return nil
}
