# Container environments for headless automated Orca acceptance (ADR-031 stage 3).
# Targets:
#   gnome: Ubuntu 26.04 with headless GNOME Shell / Mutter + XWayland + Orca 50 + speech-dispatcher dummy
#   x11:   Ubuntu 24.04 with Xvfb + Openbox + Orca + at-spi2-core 2.52 + speech-dispatcher dummy
#
# Local acceleration example (reusing an existing GNOME base image):
#   docker build --target gnome --build-arg GNOME_BASE=ambi-arm64-accept-fast:gnome \
#     -f scripts/linux/orca-accept.Dockerfile -t ambi-orca-accept:gnome .

ARG GNOME_BASE=ubuntu:26.04
ARG X11_BASE=ubuntu:24.04

FROM ${GNOME_BASE} AS gnome
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    dbus-x11 \
    at-spi2-core \
    gnome-shell \
    mutter \
    libei1 \
    xwayland \
    xdg-desktop-portal \
    xdg-desktop-portal-gtk \
    xdg-desktop-portal-gnome \
    orca \
    speech-dispatcher \
    speech-dispatcher-espeak-ng \
    python3 \
    python3-gi \
    python3-dbus \
    python3-speechd \
    gir1.2-atspi-2.0 \
    xdotool \
    x11-utils \
    libxtst6 \
    mesa-vulkan-drivers \
    libvulkan1 \
    fonts-dejavu-core \
    && rm -rf /var/lib/apt/lists/*

FROM ${X11_BASE} AS x11
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    dbus-x11 \
    at-spi2-core \
    xvfb \
    xauth \
    openbox \
    orca \
    speech-dispatcher \
    speech-dispatcher-espeak-ng \
    python3 \
    python3-gi \
    python3-dbus \
    python3-speechd \
    gir1.2-atspi-2.0 \
    xdotool \
    x11-utils \
    libxtst6 \
    mesa-vulkan-drivers \
    libvulkan1 \
    fonts-dejavu-core \
    && rm -rf /var/lib/apt/lists/*
