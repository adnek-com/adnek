# Map geometry

Choropleth outlines for the Locations report. Fetched on demand, never bundled.

| File                                     | Source                                                       | Projection                           | Feature key `iso`                |
| ---------------------------------------- | ------------------------------------------------------------ | ------------------------------------ | -------------------------------- |
| `world.geojson`                          | Natural Earth 1:110m admin-0 countries (Antarctica removed)  | Natural Earth                        | ISO 3166-1 alpha-2 (`ISO_A2_EH`) |
| `europe.geojson`                         | Natural Earth 1:50m admin-0, clipped to 25°W–45°E, 34°N–72°N | LAEA Europe (EPSG:3035 parameters)   | ISO 3166-1 alpha-2               |
| `de.geojson`, `at.geojson`, `ch.geojson` | Natural Earth 1:10m admin-1 states and provinces             | LAEA Europe                          | ISO 3166-2 (`DE-BY`)             |
| `us.geojson`                             | Natural Earth 1:10m admin-1                                  | Albers USA (Alaska and Hawaii inset) | ISO 3166-2 (`US-CA`)             |

Coordinates are projected metres × 0.0001 (1 unit = 10 km), rounded to 1 km, so the map renders them
linearly (`aspectScale: 1`). `src/lib/region-names.ts` (English names of the admin-1 codes) is generated
by the same script.

**Licence:** Natural Earth is in the public domain (https://www.naturalearthdata.com/about/terms-of-use/).
No attribution is required. Boundaries follow Natural Earth's de facto view and are not a political statement.

## Regenerate

```sh
mkdir -p /tmp/ne && cd /tmp/ne
base=https://raw.githubusercontent.com/nvkelso/natural-earth-vector/master/geojson
for f in ne_110m_admin_0_countries ne_50m_admin_0_countries ne_10m_admin_1_states_provinces; do
  curl -fsSLO "$base/$f.geojson"
done
cd -  # back to web/
node scripts/build-geo.mjs /tmp/ne   # runs mapshaper 0.6 via npx; then: pnpm exec biome format --write src/lib/region-names.ts
```

Budgets (gzip): world ≤ 120 KB, each other file ≤ 60 KB. Current: world 53 KB, europe 18 KB, us 14 KB,
de 5 KB, ch 4 KB, at 3 KB.
