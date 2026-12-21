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

func persistImportedDetached(w dep.Shared) error {
	w.SaveDetached() // want "the error of w.SaveDetached is dropped"
	return nil
}

func persistImportedRebound(w *dep.Shared) error {
	w.SaveRebound() // want "the error of w.SaveRebound is dropped"
	return nil
}
