package provider

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"time"
)

type ChannelsFile struct {
	Channels []Channel `json:"channels"`
}

func WriteChannelsJSON(w io.Writer, channels []Channel) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(ChannelsFile{Channels: channels})
}

func XMLTV(schedules []Schedule) ([]byte, error) {
	out := xmltv{Generator: "multicast-relay"}
	seenChannels := make(map[string]bool)
	for _, schedule := range schedules {
		ch := schedule.Channel
		id := ch.ID
		if id == "" {
			id = ch.Name
		}
		if id == "" || seenChannels[id] {
			continue
		}
		seenChannels[id] = true
		xch := xmltvChannel{ID: id, DisplayName: []xmltvText{{Value: firstNonEmpty(ch.Name, id)}}}
		if ch.Logo != "" {
			xch.Icon = &xmltvIcon{Src: ch.Logo}
		}
		out.Channels = append(out.Channels, xch)
	}
	for _, schedule := range schedules {
		channelID := schedule.Channel.ID
		if channelID == "" {
			channelID = schedule.Channel.Name
		}
		if channelID == "" {
			continue
		}
		for _, program := range schedule.Programs {
			if program.Title == "" || program.Start.IsZero() || program.Stop.IsZero() || !program.Stop.After(program.Start) {
				continue
			}
			xp := xmltvProgramme{
				Start:   xmltvTime(program.Start),
				Stop:    xmltvTime(program.Stop),
				Channel: channelID,
				Title:   []xmltvText{{Lang: "zh", Value: program.Title}},
			}
			if program.Description != "" {
				xp.Desc = &xmltvText{Lang: "zh", Value: program.Description}
			}
			out.Programmes = append(out.Programmes, xp)
		}
	}
	data, err := xml.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal xmltv: %w", err)
	}
	return append([]byte(xml.Header), data...), nil
}

type xmltv struct {
	XMLName    xml.Name         `xml:"tv"`
	Generator  string           `xml:"generator-info-name,attr,omitempty"`
	Channels   []xmltvChannel   `xml:"channel"`
	Programmes []xmltvProgramme `xml:"programme"`
}

type xmltvChannel struct {
	ID          string      `xml:"id,attr"`
	DisplayName []xmltvText `xml:"display-name"`
	Icon        *xmltvIcon  `xml:"icon,omitempty"`
}

type xmltvProgramme struct {
	Start   string      `xml:"start,attr"`
	Stop    string      `xml:"stop,attr"`
	Channel string      `xml:"channel,attr"`
	Title   []xmltvText `xml:"title"`
	Desc    *xmltvText  `xml:"desc,omitempty"`
}

type xmltvText struct {
	Lang  string `xml:"lang,attr,omitempty"`
	Value string `xml:",chardata"`
}

type xmltvIcon struct {
	Src string `xml:"src,attr"`
}

func xmltvTime(t time.Time) string {
	_, offset := t.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	return fmt.Sprintf("%s %s%02d%02d", t.Format("20060102150405"), sign, offset/3600, (offset%3600)/60)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
