package enrich

import (
	"strings"

	"github.com/bogem/id3v2/v2"
)

// FrameLabel is the ID3 frame holding the publisher, which is the label.
const FrameLabel = "TPUB"

// Fields are the three tags enrich changes.
type Fields struct{ Genre, Label, Year string }

type fileTags struct {
	Artist, Title string
	Fields
}

func fieldsOf(tag *id3v2.Tag) Fields {
	return Fields{
		Genre: tag.Genre(),
		Label: tag.GetTextFrame(FrameLabel).Text,
		Year:  tag.Year(),
	}
}

func readFile(path string) (fileTags, error) {
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		return fileTags{}, err
	}
	defer tag.Close()
	return fileTags{Artist: tag.Artist(), Title: tag.Title(), Fields: fieldsOf(tag)}, nil
}

// queryText makes a tag value usable in a search: ID3v2.4 joins multiple
// values with NUL, which becomes a space.
func queryText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\x00", " "))
}
