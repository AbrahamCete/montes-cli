# montes-cli

Command-line tool and read-only MCP server for Spain's forests, drove roads, wetlands, and
forest inventory. It queries the public WFS of the
[Inventario Español del Patrimonio Natural y de la Biodiversidad (IEPNB)](https://iepnb.gob.es),
published by MITECO. No account or API key is needed.

| Command | Data | Records (2026-12-24) |
| --- | --- | --- |
| `forests` | Forest properties, including the public-utility catalogue (MUP) | 29,840 (16,627 MUP) |
| `vias` | Drove roads (vías pecuarias) of the general network (RGVP) | 33,056 |
| `inventory` | Fourth National Forest Inventory plots (IFN4) | 60,606 |
| `wetlands` | Spanish Wetland Inventory (IEZH) | 1,425 |
| `designations` | Ramsar sites, UNESCO biosphere reserves, UNESCO geoparks | 76 / 55 / 18 |

For Red Natura 2000 and protected natural areas, use
[natura2000-cli](https://github.com/AbrahamCete/natura2000-cli). The two tools share no layers.

## Install

With Go 1.24 or later:

```bash
go install github.com/AbrahamCete/montes-cli/cmd/montes@latest
```

Or from a clone:

```bash
CGO_ENABLED=0 go build -o montes ./cmd/montes
```

The binary uses only the Go standard library.

## Use

```bash
# Public-utility forests in Madrid owned by Rascafría (case and accents do not matter)
montes forests --province Madrid --mup --owner rascafria

# Royal drove roads in one municipality, by INE code
montes vias --municipality 47186 --type canada --human

# Everything a layer has around a point
montes forests --lat 40.8 --lon -3.97 --radius-m 2000

# Wetlands, designations, and inventory plots
montes wetlands --region Andalucía --name dulce
montes designations --type ramsar --region Extremadura
montes inventory --province Madrid --species 21 --limit 5

# Records with an exact code (see "Codes" below)
montes forests --code UPES1200039

# Supported layers and their coverage (offline)
montes layers --human
```

Output is JSON; add `--human` for text. Run `montes help <command>` for every filter.

Results come in pages of 20 (`--limit`, up to 200). `number_matched` is the upstream total,
`truncated` says whether more records exist, and `next_offset` is the `--offset` of the next
page. When upstream does not report a total, the first two are `null`.

| Exit code | Meaning |
| --- | --- |
| `0` | Success, including a search with no matches |
| `1` | Network, upstream, rate-limit (403/429), malformed response, or output error |
| `2` | Invalid command, flag, filter, or `MONTES_BASE_URL` |
| `3` | No record has the requested `--code` |

## MCP server

`montes mcp` serves MCP over stdio. Client configuration:

```json
{ "command": "montes", "args": ["mcp"] }
```

| Tool | Searches |
| --- | --- |
| `montes_search_forests` | Forest properties and MUP |
| `montes_search_vias_pecuarias` | Drove roads |
| `montes_search_wetlands` | Wetland inventory |
| `montes_search_designations` | Ramsar, biosphere reserves, geoparks |
| `montes_search_inventory` | IFN4 plots |

Every tool is read-only and takes the same filters as its command.

## Reading the data

- **Not a legal record.** Point filters compare bounding boxes, so a record may lie outside the
  radius. Check boundaries and ownership with the regional authority.
- **Absent means not recorded.** Blank upstream values are omitted. IEPNB stores a forest flag as
  1 or nothing, and an unrecorded area as 0, so neither is shown as "no" or "0 ha". In inventory
  plots, a mean diameter or dominant height of 0 is omitted when the plot has trees; on treeless
  plots 0 is kept as a real value. Fuel model 0 means "not applicable" and is always omitted.
- **Coverage is uneven.** Drove roads cover 37 provinces, inventory plots 42 (none in Andalucía),
  and wetlands 10 regions. No match does not prove that nothing exists.
- **Codes.** Catalogue codes can repeat: one forest `code` may cover hundreds of properties, and
  `--code` returns all of them. `property_id` is unique, and `--code` accepts it too. Drove roads
  with the upstream placeholder `00000000000` are shown without a code. Municipality codes always have five digits here, although upstream drops the leading
  zero in drove roads. Some records in Burgos, Segovia, and other provinces use upstream codes that
  start with 53, which are accepted as they are. Inventory species are numeric IFN codes; upstream gives no names.
- **Places.** Province and region filters accept official INE forms such as `Coruña, A` and
  `Alicante/Alacant`. Island names work too, but only `forests` can narrow to one island; `vias` and
  `inventory` search its whole province and say so in a warning.
- **Dates.** `declared_on` corrects a time-zone shift in the upstream value. All dates observed are
  31 December, so treat them as a year. Other dates are shown as upstream wrote them.
- **Units.** IFN4 values use the units in each field name. They are inferred from the
  published inventory, because the service does not state them.
- **No geometries.** Polygons and lines are never downloaded. Inventory plots include their point.

## Network behavior

Requests are HTTPS `GET`s to `https://iepnb.gob.es/geoserver/wfs`, limited to 16 MiB each. Only
HTTP 503 is retried, once, and only if any `Retry-After` is at most 5 seconds. Redirects must keep
the same origin, path, and query. `HTTP_PROXY` and `HTTPS_PROXY` are honored.

For local testing, `MONTES_BASE_URL` accepts a loopback origin such as `http://localhost:8080`,
bypasses proxies, and marks the output. Any other value, including a blank one, exits with code 2.

## Develop

```bash
go test -race ./...
MONTES_LIVE=1 go test -count=1 -run TestLive ./...   # queries the real service
```

## License and attribution

The code is [MIT](LICENSE). The data is **IEPNB / MITECO**, licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) unless the
[IEPNB legal notice](https://iepnb.gob.es/aviso-legal) says otherwise. Keep the attribution when you
reuse it. This project is not affiliated with MITECO.
