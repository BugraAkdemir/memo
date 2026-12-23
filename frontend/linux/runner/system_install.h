#ifndef MEMO_SYSTEM_INSTALL_H_
#define MEMO_SYSTEM_INSTALL_H_

#include <glib.h>

// Whether the operating system brought this Memo. It says so with an empty
// file "updated-by-system" beside the program (internal/bysystem, and
// lib/core/system_install.dart for the Dart side).
//
// Such a Memo has one window per person, no mascot and no tray icon, and it
// leaves the frame of its window to the desktop.
gboolean part_of_system();

#endif  // MEMO_SYSTEM_INSTALL_H_
