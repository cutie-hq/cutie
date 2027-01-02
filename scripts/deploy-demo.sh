#!/bin/sh
# deploy-demo.sh DIR [--push]: check the live demo's build (`make demo`, T-259)
# and stage it as one commit for GitHub Pages: the files, CNAME
# (demo.cutie.sh) and .nojekyll (Jekyll would drop _app/). With --push it
# force-pushes that commit to cutie-hq/demo's gh-pages branch, authenticated
# by DEMO_DEPLOY_TOKEN (a fine-grained token with contents: write on
# cutie-hq/demo only, in the `demo` Environment). Without --push it stops
# there: site.yml and release.yml's pull request runs use that as a dry run.
set -eu

fail() { echo "::error::deploy-demo: $*" >&2; exit 1; }
# Anything else is refused, so a typo can't pass as a dry run.
case $#:${2:-} in 1: | 2:--push) ;; *) fail "usage: deploy-demo.sh DIR [--push]" ;; esac
dir=$1
push=${2:-}
version=${VERSION:-$(git describe --always --dirty 2>/dev/null || echo dev)}

# The build: the app, its SPA fallback for deep links, and the demo bundle
# (the banner text and the preview tags are only in a VITE_CUTIE_DEMO=1 build).
[ -f "$dir/index.html" ] || fail "$dir/index.html is missing: run make demo"
cmp -s "$dir/index.html" "$dir/404.html" || fail "$dir/404.html must be a copy of index.html (the SPA fallback)"
grep -rqF 'runs entirely in your browser' "$dir/_app" || fail "$dir is not a demo build (no banner)"
# Its link-preview tags (T-269) are in the static page: crawlers run no script.
grep -qF 'property="og:image"' "$dir/index.html" || fail "$dir/index.html has no og:image: the demo's preview tags are missing"
# The demo promises nothing leaves the browser: no analytics (T-262).
if grep -rqF plausible.io "$dir"; then fail "$dir mentions plausible.io: the demo sends no analytics"; fi
# The build comes from a job that ran npm's install scripts. A .git in it
# would configure, and run, the git below, which holds DEMO_DEPLOY_TOKEN.
if [ -e "$dir/.git" ] || [ -L "$dir/.git" ]; then fail "$dir/.git exists: a demo build holds no git metadata"; fi

if [ "$push" = --push ] && [ -z "${DEMO_DEPLOY_TOKEN:-}" ]; then
	fail "DEMO_DEPLOY_TOKEN is not set: it lives in the demo Environment"
fi

site=$(mktemp -d)
trap 'rm -rf "$site"' EXIT
cp -R "$dir/." "$site/"
echo demo.cutie.sh >"$site/CNAME"
: >"$site/.nojekyll"
git -C "$site" init -q -b gh-pages
git -C "$site" add -A
git -C "$site" -c user.name='github-actions[bot]' -c user.email='41898282+github-actions[bot]@users.noreply.github.com' \
	commit -q -m "Deploy the demo, cutie $version"
files=$(git -C "$site" ls-files | wc -l | tr -d ' ')

if [ "$push" != --push ]; then
	echo "deploy-demo: dry run, staged $files files for cutie $version; not pushed"
	exit 0
fi
# One orphan commit each time, so gh-pages keeps no history. git reads the
# token from the environment through a credential helper given for this push
# alone (after clearing any other), so it is never in a command line or a git
# config.
export DEMO_DEPLOY_TOKEN
git -C "$site" -c credential.helper= \
	-c 'credential.helper=!f() { if [ "$1" = get ]; then printf "username=x-access-token\npassword=%s\n" "$DEMO_DEPLOY_TOKEN"; fi; }; f' \
	push -q --force https://github.com/cutie-hq/demo.git gh-pages
echo "deploy-demo: pushed $files files for cutie $version to cutie-hq/demo gh-pages"
