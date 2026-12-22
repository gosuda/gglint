package finding

import (
	"strconv"
	"strings"
)

const physicalRelatedPrefix = "gglint-internal-physical-position:"

func EncodePhysicalPosition(pos Position) string {
	return physicalRelatedPrefix + strconv.Itoa(pos.Line) + ":" + strconv.Itoa(pos.Column) + ":" + strconv.Quote(pos.Path)
}

func DecodePhysicalPosition(message string) (Position, bool) {
	payload, ok := strings.CutPrefix(message, physicalRelatedPrefix)
	if !ok {
		return Position{}, false
	}
	line, rest, ok := strings.Cut(payload, ":")
	if !ok {
		return Position{}, false
	}
	column, quoted, ok := strings.Cut(rest, ":")
	if !ok {
		return Position{}, false
	}
	lines, err := strconv.Atoi(line)
	if err != nil {
		return Position{}, false
	}
	columns, err := strconv.Atoi(column)
	if err != nil {
		return Position{}, false
	}
	path, err := strconv.Unquote(quoted)
	if err != nil {
		return Position{}, false
	}
	return Position{Path: path, Line: lines, Column: columns}, true
}
