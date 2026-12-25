# Match the pinned Weston and sway CI environment, with X11 and GPU tools.
FROM golang:1.27.3 AS go
FROM ubuntu:26.10@sha256:1c2a84ae3f2a24aeb97cded5b41f0211b441662f1a188cbd2e139e7625f6f1d6

COPY --from=go /usr/local/go /usr/local/go
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      ca-certificates curl git unzip python3 gcc libc6-dev \
      weston=16.0.0-1 sway=1.12-1 libwlroots-0.20=0.20.2-1 wtype=0.4-3build1 \
      wayland-utils=1.3.0-1 wayland-protocols=1.49-1 libwayland-bin=1.26.0-1 \
      libwayland-dev=1.26.0-1 libwayland-client0=1.26.0-1 libwayland-cursor0=1.26.0-1 libxkbcommon0=1.13.1-1 \
      mesa-vulkan-drivers=26.2.4-1ubuntu1 libvulkan1=1.4.357.0-1 vulkan-tools=1.4.341.0+dfsg1-1 \
      libvulkan-dev=1.4.357.0-1 vulkan-validationlayers=1.4.357.0-1 spirv-tools=2026.3~rc1-1ubuntu1 \
      xkb-data libx11-data fonts-dejavu-core fonts-noto-cjk dbus-daemon dbus-session-bus-common \
      at-spi2-core python3-gi gir1.2-atspi-2.0 zenity adwaita-icon-theme xvfb xauth x11-utils x11-xserver-utils libxtst6 libxi6 libxrandr2 \
 && rm -rf /var/lib/apt/lists/*

ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local GOFLAGS=-mod=readonly
WORKDIR /src
