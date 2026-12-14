// Package ime tests text input through real Linux input methods: fcitx5
// (XIM frontend, pinyin) and IBus (ibus-x11, libpinyin) drive a small ambi
// app in a real X window with XTEST key presses. The tests run only with
// AMBI_IME_TESTS=fcitx5 or AMBI_IME_TESTS=ibus; scripts/linux/ime-test.sh
// sets up the X server, D-Bus session and environment
// (scripts/linux/ime.Dockerfile has the packages).
//
// The composition is not part of the Agent tree (D047), so the tests read
// it from the X11 platform's input method trace (AMBI_X11_IME_TRACE=1) and
// check that it is drawn with screenshots; committed text is checked
// through the bound values in the Agent tree.
package ime
