# Brand assets (T-263)

Each file here is the brand's own official asset, byte-identical to the
download: renamed, never edited, redrawn or recoloured. Don't optimise or
reformat them. To update one, download it again from its source and record the
new date and sha256 here. The web UI's sign-in brands follow the same rule
(`web/src/lib/auth/brands/SOURCES.md`).

All downloaded 2026-12-28.

| File | Original name | Source | sha256 |
|---|---|---|---|
| `github-invertocat-black.svg` | `GitHub Logos/SVG/GitHub_Invertocat_Black.svg` in the zip | https://brand.github.com/GitHub_Logos.zip, linked ("Download the logo files") from https://brand.github.com/foundations/logo, which allows the Invertocat "as a social button to link to your GitHub profile or project", in black or white, unmodified | `693d7abe6f899646cc2e96856723b45e95f71885a54910b2749f6decdf7e1ee1` |

Check every file against the table from this folder (bash or zsh); the sed
turns the table's rows into `sha256sum -c` lines:

```sh
sha256sum -c <(sed -n 's/^| `\([^`]*\)` |.*| `\([0-9a-f]\{64\}\)` |$/\2  \1/p' SOURCES.md)
```

Or compare with a fresh download.
