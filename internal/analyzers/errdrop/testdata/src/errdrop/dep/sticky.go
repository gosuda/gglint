package dep

import "errors"

type Copy struct{ err error }

func (w Copy) Save() error {
	w.err = errors.New("lost")
	return w.err
}

func (w Copy) Err() error { return w.err }

func persist(w Copy) error {
	w.Save() // want "the error of w.Save is dropped"
	return nil
}

type Shared struct{ *Copy }

func (w Shared) Save() error {
	w.err = errors.New("retained")
	return w.err
}

func (w Shared) Err() error { return w.err }

func persistShared(w Shared) error {
	w.Save()
	return nil
}
