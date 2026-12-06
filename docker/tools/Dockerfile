# Phase 0 tools image: APK download, extraction, patching and signing.
# Everything runs here; nothing is installed on the host machine.
FROM debian:trixie-slim

ARG DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates curl git unzip zip aria2 jq xxd file \
      python3 python3-venv \
      openjdk-21-jre-headless apksigner zipalign apktool \
 && rm -rf /var/lib/apt/lists/*

# Python dependencies isolated in a venv
RUN python3 -m venv /opt/venv \
 && /opt/venv/bin/pip install --no-cache-dir "pycryptodome==3.*"
ENV PATH=/opt/venv/bin:$PATH

# tools/patch_apk.py (joppe2001) looks for the Android build-tools at the macOS SDK path:
# we expose the Debian binaries there, without modifying their script.
RUN mkdir -p /root/Library/Android/sdk/build-tools/36.1.0 \
 && ln -s /usr/bin/zipalign  /root/Library/Android/sdk/build-tools/36.1.0/zipalign \
 && ln -s /usr/bin/apksigner /root/Library/Android/sdk/build-tools/36.1.0/apksigner

WORKDIR /work
