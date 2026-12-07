package canon

import (
	"fmt"
	"strings"
)

// The managed instruction block. bearcub owns only the text between these two
// marker lines inside an agent's instruction file.
const (
	BlockBegin = "<!-- bearcub:begin -->"
	BlockEnd   = "<!-- bearcub:end -->"
)

// FindBlock locates the managed block in src. start is the offset of the
// begin marker's line; end is the offset just past the end marker's line
// (including its newline when it has one). found is false when src has no
// markers at all. Unpaired or repeated markers are an error, because
// replacing the wrong text would break the user's own content.
func FindBlock(src string) (start, end int, found bool, err error) {
	var beginCount, endCount int
	var beginOff, endOff int
	off := 0
	for _, line := range strings.SplitAfter(src, "\n") {
		switch strings.TrimSpace(line) {
		case BlockBegin:
			beginCount++
			beginOff = off
		case BlockEnd:
			endCount++
			endOff = off + len(line)
		}
		off += len(line)
	}
	if beginCount == 0 && endCount == 0 {
		return 0, 0, false, nil
	}
	if beginCount != 1 || endCount != 1 || endOff <= beginOff {
		return 0, 0, false, fmt.Errorf("malformed bearcub block: want one %s followed by one %s", BlockBegin, BlockEnd)
	}
	return beginOff, endOff, true, nil
}

// StripBlock removes the managed block from src, if one is present and well
// formed. It is used when importing, so a bearcub block written by an earlier
// apply does not come back as a prompt.
func StripBlock(src string) string {
	start, end, found, err := FindBlock(src)
	if err != nil || !found {
		return src
	}
	return src[:start] + src[end:]
}
