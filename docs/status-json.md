# status.json

`GET /status.json` says the same thing as the front page of the status page, for scripts, badges and other dashboards. It needs no sign-in, and any website may read it (`Access-Control-Allow-Origin: *`). The static copy includes it too.

Internal components and incidents are omitted. Public and internal incidents share a numbering sequence, so gaps in public numbers can hint at incidents visitors cannot see.

## Reading it

- Ask at most every 15 seconds. The server builds it at most once every 5 seconds and answers `If-None-Match` with 304.
- Check `asOf`. A static copy, or a server that has lost its database, can give you an old one.
- Check `version`. It changes only when a field is removed or changes meaning. New fields and new values can appear at any time, so ignore what you don't know.
- Times are UTC in RFC 3339. A field that has no value is `null`, and a list with nothing in it is `[]`.

## Fields

| Field | Type | Meaning |
| --- | --- | --- |
| `version` | integer | `1` |
| `asOf` | time | When this was built |
| `page.title`, `page.url` | string | The status page's name and address |
| `status` | status | The state shown at the top of the page |
| `headline` | string | The sentence at the top of the page, such as "Photos is unavailable" |
| `components` | list | In the order of the page |
| `incidents` | list | Open incidents, newest first |
| `maintenance` | list | Windows under way, then planned ones, earliest first |

A **status** is `operational`, `maintenance`, `degraded` or `outage`.

### Component

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | Stays the same when the component is renamed |
| `name`, `description` | string | |
| `group` | string or null | Name of its group |
| `status` | status | |
| `since` | time | When it got this status |
| `uptime` | object or null | Null when the page doesn't show uptime |
| `uptime.days` | integer | How many days it covers. Fewer than the page shows for a component that's newer than that |
| `uptime.percent` | number or null | Time not in `outage`, leaving maintenance out. Null without data |

### Incident

| Field | Type | Meaning |
| --- | --- | --- |
| `number` | integer | |
| `url` | string | Its page |
| `title` | string | |
| `status` | string | `investigating`, `identified` or `monitoring` |
| `openedAt` | time | |
| `components` | list of strings | Names of the components it affects, or that it did once they've all recovered |
| `updates` | list | Newest first |

### Maintenance

| Field | Type | Meaning |
| --- | --- | --- |
| `id`, `url`, `title` | string | |
| `description` | string | Markdown |
| `status` | string | `scheduled` or `active` |
| `startsAt`, `endsAt` | time | As planned |
| `components` | list of strings | Names of the components it covers |
| `updates` | list | Newest first |

### Update

| Field | Type | Meaning |
| --- | --- | --- |
| `status` | string | The status the incident or window had at the time |
| `body` | string | Markdown as it was written, which can contain HTML. Sanitise it before you show it as HTML |
| `at` | time | |
| `editedAt` | time or null | |

## Example

```json
{
  "version": 1,
  "asOf": "2026-12-20T12:26:00Z",
  "page": { "title": "Example Cloud", "url": "https://status.example.com/" },
  "status": "outage",
  "headline": "Photos is unavailable",
  "components": [
    {
      "id": "cmp_01ma8gvmcs45agz25j49caw5hm",
      "name": "Photos",
      "description": "Backup and browsing for everyone's pictures",
      "group": null,
      "status": "outage",
      "since": "2026-12-20T12:00:00Z",
      "uptime": { "days": 90, "percent": 99.87 }
    }
  ],
  "incidents": [
    {
      "number": 4,
      "url": "https://status.example.com/incidents/4",
      "title": "Photos is unavailable",
      "status": "identified",
      "openedAt": "2026-12-20T12:00:00Z",
      "components": ["Photos"],
      "updates": [
        {
          "status": "identified",
          "body": "The database behind Photos stopped. We're going back to the previous version.",
          "at": "2026-12-20T12:22:00Z",
          "editedAt": null
        }
      ]
    }
  ],
  "maintenance": []
}
```
