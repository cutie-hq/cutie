# Provider brand assets (T-127)

Each file here is the provider's own official asset, byte-identical to the
download: renamed, never edited, redrawn or recoloured (comment 763 on
T-127). Don't optimise or reformat them. A provider with no official asset
gets the generic sign-in button instead. To update one, download it again
from its source and record the new date and sha256 here.

All downloaded 2026-11-29.

| File | Original name | Source | sha256 |
|---|---|---|---|
| `google-light.svg` | `Android + Web/SVG/Light/Theme=Light, Show text=Yes, Shape=Square, Platform=Android+Web.svg` in the zip | https://developers.google.com/static/identity/images/signin-assets.zip, linked from https://developers.google.com/identity/branding-guidelines | `9dbc9beb1660ca4de76a724cae014be02b22ecdd8124282318f9f0362579474c` |
| `google-dark.svg` | `Android + Web/SVG/Dark/Theme=Dark, Show text=Yes, Shape=Square, Platform=Android+Web.svg` in the zip | same zip | `790f35a6cea01d512d8c0cbf51d6277219a17206a67471fc3329dfffa0ede293` |
| `microsoft-light.svg` | `ms-symbollockup_signin_light.svg` | https://learn.microsoft.com/en-us/entra/identity-platform/media/howto-add-branding-in-apps/ms-symbollockup_signin_light.svg, linked from https://learn.microsoft.com/en-us/entra/identity-platform/howto-add-branding-in-apps | `e06fb6b9c489d5719260945b5b9108f12fedd77e61206229f5fdd77a060e77a8` |
| `microsoft-dark.svg` | `ms-symbollockup_signin_dark.svg` | https://learn.microsoft.com/en-us/entra/identity-platform/media/howto-add-branding-in-apps/ms-symbollockup_signin_dark.svg | `3f7dfc3df9b510da57a925cf1ece829545fc11a3d30e75a07b3accf55d3b7755` |
| `gitlab.svg` | `gitlab-logo-500-rgb.svg` (Logomark, full colour) | https://about.gitlab.com/images/press/gitlab-logo-500-rgb.svg, linked from https://about.gitlab.com/press/press-kit/ | `d8522f9bb83b35bcf0ab6e7fc25a312c26120028af308bec1dd9d20e15c1a615` |
| `okta-black.png` | `Logos/Okta Logos/Okta Aura Lockup/Okta_Aura Lockup_Black_RGB.png` in the zip | https://www.okta.com/sites/default/files/2026-11/logos-11062026.zip, linked from https://www.okta.com/press-room/media-assets/ (use under https://www.okta.com/terms-of-use-for-okta-content/: no modification) | `71ec30d0f5d27a0e355356a061c03d04772ed255555099390e4235ada2c7443a` |
| `okta-white.png` | `Logos/Okta Logos/Okta Aura Lockup/Okta_Aura Lockup_White_RGB.png` in the zip | same zip | `ee29fd106a3948dabcea9d7a7d0648ce43b64a7eb404e16bdcbad278acb2350c` |
| `auth0-black.png` | `Logos/Auth0 Logos/Auth0 Shield Lockup/Auth0_Shield Lockup_Black_RGB.png` in the zip | same Okta zip (auth0.com/press redirects to Okta's press room) | `319ce25845980a3d4b9d2be6cb00936455c641b8b9697947e70bbebff496890d` |
| `auth0-white.png` | `Logos/Auth0 Logos/Auth0 Shield Lockup/Auth0_Shield Lockup_White_RGB.png` in the zip | same Okta zip | `45f61bcf3bed9a7556734326e122a412fd6350efac426e0bb70f4fcf876b96f0` |
| `keycloak.svg` | `logo/icon.svg` | https://raw.githubusercontent.com/keycloak/keycloak-misc/main/logo/icon.svg (https://github.com/keycloak/keycloak-misc/tree/main/logo) | `488472bcd75c7cfe6442c8f2248cf0d7cb57d3faed00be9b59e1744a8cbd2ad2` |
| `authentik-color.svg` | `icon-color.svg` | https://goauthentik.io/img/press-kit/icon-color.svg, linked from https://goauthentik.io/press/ | `3332dc8584a2cf40769a954c1d9b2c31a5fcbdaced6aa8850139c862fbc44c6d` |
| `authentik-white.svg` | `icon-white.svg` (the kit: "use the white variants on dark backgrounds") | https://goauthentik.io/img/press-kit/icon-white.svg | `b1fa0bc93f585e77285acff42a401e096dd54f71524bf0bcc43276718f98e398` |

Check every file against the table from this folder (bash or zsh); the sed
turns the table's rows into `sha256sum -c` lines:

```sh
sha256sum -c <(sed -n 's/^| `\([^`]*\)` |.*| `\([0-9a-f]\{64\}\)` |$/\2  \1/p' SOURCES.md)
```

Or compare with a fresh download.
