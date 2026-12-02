package event

import (
	"time"
)

type MediaSource interface {
	EventSource

	// MediaList returns the names of all media.
	MediaList() []string

	// MediaFiles returns the names of all media with the time of their last modification.
	MediaFiles() []MediaFile
}

// MediaFile is a media with the time of its last modification.
type MediaFile struct {
	Name         string
	LastModified time.Time
}

type MediaEvent struct {
	Action    string
	Name      string
	Timestamp time.Time
}

// NewMediaEvent returns a media event with the current time as timestamp.
func NewMediaEvent(action string, name string) *MediaEvent {
	return NewMediaEventWithTime(action, name, time.Now())
}

// NewMediaEventWithTime returns a media event with the given timestamp, e.g. the
// time of the last modification of a file.
func NewMediaEventWithTime(action string, name string, timestamp time.Time) *MediaEvent {
	return &MediaEvent{
		Action:    action,
		Name:      name,
		Timestamp: timestamp,
	}
}

func (e *MediaEvent) Clone() Event {
	return &MediaEvent{
		Action:    e.Action,
		Name:      e.Name,
		Timestamp: e.Timestamp,
	}
}
