package errdrop

import (
	"bufio"
	"bytes"
	"io"
)

type splitScanner struct {
	*bufio.Reader
	tokens io.ByteScanner
}

func (s *splitScanner) ReadByte() (byte, error) {
	return s.tokens.ReadByte()
}

func discardOnFailure(r *bufio.Reader) error {
	_, err := r.Peek(2)
	if err != nil {
		r.Discard(2) // want "the error of r.Discard is dropped"
		return nil
	}
	return nil
}

func negativeDiscard(r *bufio.Reader) error {
	if _, err := r.Peek(2); err == nil {
		r.Discard(-1) // want "the error of r.Discard is dropped"
		return nil
	}
	return nil
}

func discardReassigned(r, other *bufio.Reader) error {
	_, err := r.Peek(2)
	if err != nil {
		return err
	}
	r = other
	r.Discard(2) // want "the error of r.Discard is dropped"
	return nil
}

func discardShadowed(r, other *bufio.Reader) error {
	_, err := r.Peek(2)
	if r := other; err == nil {
		r.Discard(2) // want "the error of r.Discard is dropped"
		return nil
	}
	return err
}

func discardShortMatch(r *bufio.Reader) error {
	buf, err := r.Peek(2)
	if bytes.Equal(buf, []byte("a")) {
		r.Discard(2) // want "the error of r.Discard is dropped"
		return nil
	}
	return err
}

func discardAfterCheck(r *bufio.Reader) error {
	_, err := r.Peek(4)
	if err != nil {
		return err
	}
	r.Discard(2)
	return nil
}

func discardAfterLen(r *bufio.Reader) error {
	buf, err := r.Peek(4)
	if len(buf) >= 2 {
		r.Discard(2)
		return nil
	}
	return err
}

func discardWithNoProof(r *bufio.Reader, force bool) error {
	_, err := r.Peek(2)
	if err == nil || force {
		r.Discard(2) // want "the error of r.Discard is dropped"
		return nil
	}
	return err
}

func unreadByteOnFailure(r io.ByteScanner) error {
	_, err := r.ReadByte()
	if err != nil {
		r.UnreadByte() // want "the error of r.UnreadByte is dropped"
		return nil
	}
	return nil
}

func unreadRuneOnFailure(r io.RuneScanner) error {
	_, _, err := r.ReadRune()
	if err == nil {
		return nil
	}
	r.UnreadRune() // want "the error of r.UnreadRune is dropped"
	return nil
}

func unreadAfterJoin(r io.ByteScanner) error {
	_, err := r.ReadByte()
	if err != nil {
		_ = err
	}
	r.UnreadByte() // want "the error of r.UnreadByte is dropped"
	return nil
}

func unreadAfterOverwrite(r io.ByteScanner) error {
	_, err := r.ReadByte()
	err = nil
	if err == nil {
		r.UnreadByte() // want "the error of r.UnreadByte is dropped"
		return nil
	}
	return err
}

func unreadAfterCheck(r io.RuneScanner) error {
	if ch, _, err := r.ReadRune(); nil == err && ch != 'x' {
		r.UnreadRune()
		return nil
	}
	return nil
}

var headerEnd = []byte("\r\n")

func discardNamedMatch(r *bufio.Reader) error {
	buf, err := r.Peek(2)
	if bytes.Equal(buf, headerEnd) {
		r.Discard(2)
		return nil
	}
	return err
}

var variableEnd = []byte("\r\n")

func discardMutablePattern(r *bufio.Reader) error {
	variableEnd = []byte("x")
	buf, err := r.Peek(2)
	if bytes.Equal(buf, variableEnd) {
		r.Discard(2) // want "the error of r.Discard is dropped"
		return nil
	}
	return err
}

func discardAfterReversedLen(r *bufio.Reader) error {
	buf, err := r.Peek(4)
	if 2 <= len(buf) {
		r.Discard(2)
		return nil
	}
	return err
}

func discardAfterReversedLenFalse(r *bufio.Reader) error {
	buf, err := r.Peek(4)
	if 2 > len(buf) {
		return err
	}
	r.Discard(2)
	return nil
}

type embeddedScanner struct {
	*bufio.Reader
}

func (s *embeddedScanner) ReadByte() (byte, error) {
	return s.Reader.ReadByte()
}

func unreadEmbeddedForward(s *embeddedScanner) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte()
		return nil
	}
	return nil
}

func unreadPromotedMismatch(s *splitScanner) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte() // want "the error of s.UnreadByte is dropped"
		return nil
	}
	return nil
}

type scannerHolder struct {
	scanner *embeddedScanner
	Reader  *bufio.Reader
}

func unreadSeparateHolderReader(h *scannerHolder) error {
	if _, err := h.scanner.ReadByte(); err == nil {
		h.Reader.UnreadByte() // want "the error of h.Reader.UnreadByte is dropped"
		return nil
	}
	return nil
}

type copiedScanner struct {
	bufio.Reader
}

func (s copiedScanner) ReadByte() (byte, error) {
	return s.Reader.ReadByte()
}

func unreadCopiedForward(s *copiedScanner) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte() // want "the error of s.UnreadByte is dropped"
		return nil
	}
	return nil
}

type nestedInner struct {
	*bufio.Reader
	other *bufio.Reader
}

func (i *nestedInner) UnreadByte() error {
	return i.other.UnreadByte()
}

type nestedScanner struct {
	*nestedInner
}

func (s *nestedScanner) ReadByte() (byte, error) {
	return s.nestedInner.ReadByte()
}

func unreadNestedForward(s *nestedScanner) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte() // want "the error of s.UnreadByte is dropped"
		return nil
	}
	return nil
}

type pointerEmbeddedCopy struct {
	*bufio.Reader
}

func (s pointerEmbeddedCopy) ReadByte() (byte, error) {
	return s.Reader.ReadByte()
}

func unreadPointerEmbeddedForward(s *pointerEmbeddedCopy) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte()
		return nil
	}
	return nil
}

type interfaceScanner struct {
	io.ByteScanner
}

func (s interfaceScanner) ReadByte() (byte, error) {
	return s.ByteScanner.ReadByte()
}

func unreadInterfaceForward(s *interfaceScanner) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte()
		return nil
	}
	return nil
}

type readerLayer struct {
	bufio.Reader
}

type layeredScanner struct {
	*readerLayer
}

func (s layeredScanner) ReadByte() (byte, error) {
	return s.readerLayer.Reader.ReadByte()
}

func unreadLayeredForward(s *layeredScanner) error {
	if _, err := s.ReadByte(); err == nil {
		s.UnreadByte()
		return nil
	}
	return nil
}
