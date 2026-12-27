package provider

import "context"

type Runtime interface {
	Providers(ctx context.Context) ([]Metadata, error)
	Metadata(ctx context.Context, name string) (Metadata, error)
	Channels(ctx context.Context, name string) ([]Channel, error)
	ChannelSchedule(ctx context.Context, name string, input ChannelScheduleInput) (*Schedule, error)
	AllSchedules(ctx context.Context, name string, input AllSchedulesInput) ([]Schedule, error)
	Live(ctx context.Context, name string, input LiveInput) (*StreamResult, error)
	Replay(ctx context.Context, name string, input ReplayInput) (*StreamResult, error)
	Custom(ctx context.Context, name, api string, input CustomInput) (any, error)
}
