package graph

import (
	"context"
	"time"

	"github.com/pancpp/nanotail-portal/device"
	"github.com/pancpp/nanotail-portal/traffic"
	"github.com/pancpp/nanotail-portal/upgrade"
)

// This file will not be regenerated automatically.
//
// It serves as dependency injection for your app, add any dependencies you require
// here.

type DeviceStatusReader interface {
	Status(context.Context) (device.Status, error)
}

type DeviceIPConfigurator interface {
	SetIP(context.Context, device.IPConfig) error
}

type DeviceHostnameConfigurator interface {
	SetHostname(context.Context, string) error
}

type NetworkActivityReader interface {
	Sample(context.Context) (device.TrafficSample, error)
}

type RoutingHostReader interface {
	RoutingStatus(context.Context) (device.RoutingStatus, error)
}

type NetworkHistoryReader interface {
	History(context.Context, time.Time) (traffic.History, error)
}

type Resolver struct {
	Device         DeviceStatusReader
	DeviceConfig   DeviceIPConfigurator
	DeviceHostname DeviceHostnameConfigurator
	Traffic        NetworkActivityReader
	RoutingHost    RoutingHostReader
	TrafficHistory NetworkHistoryReader
	Upgrades       *upgrade.Service
}
