# Linux input method test environment: thin layer over scripts/linux/gui.Dockerfile
# (shared Ubuntu 26.10, Go 1.27.3, Vulkan, and Wayland/X11 base) adding private
# Xorg, openbox, real input method frameworks (fcitx5, ibus + Chinese pinyin),
# and UTF-8 locales. See scripts/linux/ime-test.sh and container-test.sh ime.
ARG BASE=ambi-gui-linux-arm64:latest
FROM ${BASE}
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      fcitx5 fcitx5-chinese-addons fcitx5-frontend-gtk3 \
      ibus ibus-libpinyin \
      dbus-x11 xdotool x11-utils x11-xserver-utils locales \
      xserver-xorg-core xserver-xorg-video-dummy openbox \
 && sed -i 's/^# *\(zh_CN.UTF-8\|en_US.UTF-8\)/\1/' /etc/locale.gen && locale-gen \
 && rm -rf /var/lib/apt/lists/*
