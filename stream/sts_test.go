package stream

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

type STSTranscriptSuite struct {
	suite.Suite
}

func TestSTSTranscriptSuite(t *testing.T) {
	suite.Run(t, new(STSTranscriptSuite))
}

func (s *STSTranscriptSuite) TestTurnDecodesTranscriptRolesAndOptionalTimestamps() {
	in, ok := (Turn{Frame: Frame{
		"type":              "input_transcript",
		"participant":       "caller",
		"segment_id":        "item-1",
		"mode":              "delta",
		"text":              "Book ",
		"snapshot":          "Book ",
		"revision":          float64(1),
		"provider_finality": "provisional",
		"capture_status":    "complete_so_far",
		"start_ms":          float64(200),
		"end_ms":            nil,
	}}).Transcript()
	s.Require().True(ok)
	s.Equal("user", in.Role)
	s.Equal("item-1", in.SegmentID)
	s.Equal("Book ", in.Snapshot)
	s.Equal(1, in.Revision)
	s.Require().NotNil(in.StartMs)
	s.EqualValues(200, *in.StartMs)
	s.Nil(in.EndMs, "JSON null timestamp must decode as nil, not &0")

	out, ok := (Turn{Frame: Frame{
		"type":         "output_transcript",
		"id":           "r1",
		"generation":   float64(2),
		"mode":         "final",
		"text":         "Booked.",
		"snapshot":     "Booked.",
		"group_closed": true,
	}}).Transcript()
	s.Require().True(ok)
	s.Equal("assistant", out.Role)
	s.Equal("r1", out.ResponseID)
	s.Equal(2, out.Generation)
	s.True(out.GroupClosed)
	s.Nil(out.StartMs)

	_, ok = (Turn{Samples: []byte{1, 2, 3, 4}}).Transcript()
	s.False(ok)
	_, ok = (Turn{Frame: Frame{"type": "response_started"}}).Transcript()
	s.False(ok)
}
