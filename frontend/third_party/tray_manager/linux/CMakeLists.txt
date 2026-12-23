cmake_minimum_required(VERSION 3.10)
set(PROJECT_NAME "tray_manager")
project(${PROJECT_NAME} LANGUAGES CXX)

# This value is used when generating builds using this plugin, so it must
# not be changed
set(PLUGIN_NAME "tray_manager_plugin")

find_package(PkgConfig REQUIRED)

# Memo: MEMO_WITHOUT_TRAY=1 builds for a system without a tray library, where
# Memo offers no tray icon (partOfSystem in lib/core/system_install.dart).
if("$ENV{MEMO_WITHOUT_TRAY}")
  set(TRAY_SOURCE "tray_manager_plugin_none.cc")
else()
  set(TRAY_SOURCE "tray_manager_plugin.cc")
endif()

add_library(${PLUGIN_NAME} SHARED
  "${TRAY_SOURCE}"
)
apply_standard_settings(${PLUGIN_NAME})
set_target_properties(${PLUGIN_NAME} PROPERTIES
  CXX_VISIBILITY_PRESET hidden)
target_compile_definitions(${PLUGIN_NAME} PRIVATE FLUTTER_PLUGIN_IMPL)
target_include_directories(${PLUGIN_NAME} INTERFACE
  "${CMAKE_CURRENT_SOURCE_DIR}/include")
target_link_libraries(${PLUGIN_NAME} PRIVATE flutter)
target_link_libraries(${PLUGIN_NAME} PRIVATE PkgConfig::GTK)

if(NOT "$ENV{MEMO_WITHOUT_TRAY}")
  pkg_check_modules(APPINDICATOR IMPORTED_TARGET ayatana-appindicator3-0.1)
  if(APPINDICATOR_FOUND)
    target_compile_definitions(${PLUGIN_NAME} PRIVATE HAVE_AYATANA)
  else()
    pkg_check_modules(APPINDICATOR IMPORTED_TARGET appindicator3-0.1)
  endif()
  if(APPINDICATOR_FOUND)
    target_link_libraries(${PLUGIN_NAME} PRIVATE PkgConfig::APPINDICATOR)
  else()
    message(
      FATAL_ERROR
      "\n"
      "The `tray_manager` package requires ayatana-appindicator3-0.1 or appindicator3-0.1. See https://github.com/leanflutter/tray_manager#linux-requirements"
    )
  endif()
endif()

# List of absolute paths to libraries that should be bundled with the plugin
set(tray_manager_bundled_libraries
  ""
  PARENT_SCOPE
)
