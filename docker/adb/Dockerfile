# Google's official ADB (platform-tools). The binary is x86_64: on an Apple Silicon Mac,
# Docker runs it through amd64 emulation. The Debian version (34.x) failed to connect
# to recent phones (Android 16) over wireless debugging.
FROM --platform=linux/amd64 debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl unzip \
 && curl -fsSL -o /tmp/pt.zip https://dl.google.com/android/repository/platform-tools-latest-linux.zip \
 && unzip -q /tmp/pt.zip -d /opt && rm /tmp/pt.zip \
 && rm -rf /var/lib/apt/lists/*
ENV PATH=/opt/platform-tools:$PATH
WORKDIR /repo
