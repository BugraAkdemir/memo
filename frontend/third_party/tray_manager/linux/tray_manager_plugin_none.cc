// Memo: the plugin of a build without a tray library (MEMO_WITHOUT_TRAY, see
// CMakeLists.txt). It opens no channel, so a call from Dart ends in a
// MissingPluginException, which lib/core/tray_controller.dart takes for "there
// is no tray here".

#include "include/tray_manager/tray_manager_plugin.h"

void tray_manager_plugin_register_with_registrar(FlPluginRegistrar* registrar) {}
