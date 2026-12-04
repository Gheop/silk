#!/bin/sh
# Installs librsvg's rsvg-convert, the fidelity harness's third renderer,
# and DejaVu fonts so text in the test files renders. Debian and Ubuntu
# runners, as root. Shared by both CIs.
set -eu

export DEBIAN_FRONTEND=noninteractive DEBCONF_NOWARNINGS=yes
apt-get update -qq
apt-get install -y -qq --no-install-recommends librsvg2-bin fonts-dejavu-core >/dev/null
rsvg-convert --version
