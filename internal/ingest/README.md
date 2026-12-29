# Connecting alert sources

Send POST requests to the source URL shown at creation. Save it privately. Rotating the URL invalidates the previous one.

A check fails until its source says that it's fine. Some tools say nothing when you delete a rule or a monitor while it fails. The incident then stays open until the responder has [looked and cleared the check](../../docs/responder.md#when-a-source-never-says-that-its-over), or until you resolve it and say that the check is wrong.

The test buttons of Kuma, Healthchecks and Grafana only mark the source as seen. They open no incident, because nothing would ever resolve it.

## Uptime Kuma

Add a Webhook notification with the JSON or form-data preset, the default POST method and the source URL.

## Alertmanager and Grafana

Add a webhook receiver in Alertmanager, or a Webhook contact point in Grafana, and leave resolved messages on. Firstline reads each alert of a group by itself. A `severity` label of `warning` or `info` means degraded, `none` means no impact, and anything else an outage.

## Healthchecks

Add a Webhook integration. Use POST, the source URL and this body for both the down and the up event. `$NAME_JSON` needs Healthchecks 3.3 or newer.

```json
{"code":"$CODE","name":$NAME_JSON,"slug":"$SLUG","status":"$STATUS","now":"$NOW","tags":"$TAGS"}
```

Tags like `host=atlas` also become labels that check rules can match. On an older version, leave the body empty and put the fields in the URL: `?code=$CODE&name=$NAME&slug=$SLUG&status=$STATUS&now=$NOW&tags=$TAGS`. Don't send them as a form body, because Healthchecks doesn't encode values there.

The code is a job's UUID, which also opens [its address in Firstline](../../docs/monitoring.md#moving-from-another-tool) once the job has moved. So the check goes by a hash of it, and the stored message has `[redacted]` in its place. A check from an earlier version is changed to that once, when Firstline starts for the first time after the upgrade.

## Netdata

Paste this at the end of `health_alarm_notify.conf` on each node that sends alerts, and replace the URL. `alarm-notify.sh test` then sends a warning, a critical and a clear for a check called `test_alarm`.

```sh
SEND_CUSTOM="YES"
DEFAULT_RECIPIENT_CUSTOM="firstline"
custom_sender() {
    curl --fail --silent --show-error --max-time 10 \
        --retry 5 --retry-max-time 60 --retry-connrefused \
        --data-urlencode "host=$host" --data-urlencode "chart=$chart" \
        --data-urlencode "name=$name" --data-urlencode "status=$status" \
        --data-urlencode "when=$when" --data-urlencode "info=$info" \
        --data-urlencode "goto_url=$goto_url" --data-urlencode "alarm_id=$alarm_id" \
        'https://firstline.example/ingest/TOKEN'
}
```

Netdata Cloud's own webhook doesn't work here. Its alerts don't say which node they're from.

Netdata sends each change of an alarm once. It sends no all-clear when the alarm itself disappears while it's raised, because its container was removed, the alarm was changed or excluded, or Netdata or its host restarted. The responder can [clear such a check](../../docs/responder.md#when-a-source-never-says-that-its-over). Let it see what Netdata says now, for example by listing the container's logs for its runner or adding a [request](../../docs/responder.md#ask-an-app-a-question) that reads Netdata's current alarms.

## Anything else

A generic webhook can send [this JSON](sources/webhook/testdata/webhook.json) with no configuration. To map a batch, use a source configuration like this. All paths other than `arrayPath` start at one entry. Omit `arrayPath` for single notifications.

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

Keys and recognized states are required. Times may be RFC 3339 or whole Unix seconds or milliseconds. Include the event time to distinguish late retries from new failures. A message over 1 MiB is refused.
