package provider

import "time"

type Metadata struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
}

type Channel struct {
	ID           string         `json:"id"`
	Number       string         `json:"number,omitempty"`
	Name         string         `json:"name"`
	Logo         string         `json:"logo,omitempty"`
	Group        string         `json:"group,omitempty"`
	URL          string         `json:"url,omitempty"`
	BackupURL    string         `json:"backupUrl,omitempty"`
	HasCatchup   bool           `json:"hasCatchup,omitempty"`
	Raw          map[string]any `json:"raw,omitempty"`
}

type Program struct {
	ID          string         `json:"id,omitempty"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Start       time.Time      `json:"start"`
	Stop        time.Time      `json:"stop"`
	CanReplay   bool           `json:"canReplay,omitempty"`
	Raw         map[string]any `json:"raw,omitempty"`
}

type Schedule struct {
	Channel  Channel   `json:"channel"`
	Programs []Program `json:"programs"`
}

type StreamResult struct {
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Transcode bool              `json:"transcode,omitempty"`
	Raw       map[string]any    `json:"raw,omitempty"`
}

type ChannelScheduleInput struct {
	Channel   Channel `json:"channel,omitempty"`
	ChannelID string  `json:"channelId,omitempty"`
	Date      string  `json:"date,omitempty"`
	Days      int     `json:"days,omitempty"`
}

type AllSchedulesInput struct {
	Days  int `json:"days,omitempty"`
	Limit int `json:"limit,omitempty"`
}

type LiveInput struct {
	Channel   Channel `json:"channel,omitempty"`
	ChannelID string  `json:"channelId,omitempty"`
}

type ReplayInput struct {
	Channel   Channel `json:"channel,omitempty"`
	ChannelID string  `json:"channelId,omitempty"`
	StartTime string  `json:"startTime,omitempty"`
	EndTime   string  `json:"endTime,omitempty"`
	Time      string  `json:"time,omitempty"`
	Program   Program `json:"program,omitempty"`
	Latest    bool    `json:"latest,omitempty"`
}

type CustomInput map[string]any
