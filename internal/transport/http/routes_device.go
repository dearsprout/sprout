package http

import (
	"net/http"
)

type deviceRoutes struct {
	*httpCore
	iosAlarmStore        iosAlarmStore
	connectorUpdates     *connectorUpdates
	iosNotificationStore iosNotificationStore
	webPushStore         webPushStore
}

func (a *deviceRoutes) register(mux *http.ServeMux, notifications bool, publicKey string) {
	a.registerIOSAlarms(mux)
	a.registerIOSNotifications(mux, notifications)
	a.registerWebPush(mux, publicKey)
}
