# Connecting alert sources

Send POST requests to the source URL shown at creation. Save it privately. Rotating the URL invalidates the previous one.

For Uptime Kuma, use the JSON or form-data webhook preset. For Alertmanager v4 and Grafana unified alerting, enable resolved notifications. Firstline reads each alert's fingerprint and status independently.

For Healthchecks, use this body for both up and down notifications.

```json
{"code":"$CODE","name":"$NAME","status":"$STATUS","now":"$NOW","tags":"$TAGS"}
```

The same fields work as form data or a query string on an empty POST. Tags like `host=atlas` also become individual labels.

For Netdata, paste [NetdataCustomSender](netdata.go) into `health_alarm_notify.conf` and replace the example URL. The generic JSON webhook accepts host, chart and alarm name or an alert ID, plus status or severity.

A generic webhook can send [this JSON](testdata/webhook.json) with no configuration. To map a batch, use a source configuration like this. All paths other than `arrayPath` start at one entry. Omit `arrayPath` for single notifications.

```json
{
  "arrayPath":"data.alerts",
  "key":"target.id",
  "name":"target.title",
  "state":"result",
  "firing":["failed","timeout"],
  "ok":["passed"],
  "summary":"details.message",
  "url":"details.link",
  "time":"details.at",
  "labels":"target.labels"
}
```

Keys and recognized states are required. Times may be RFC 3339 or Unix seconds or milliseconds. Include the event time to distinguish late retries from new failures.
