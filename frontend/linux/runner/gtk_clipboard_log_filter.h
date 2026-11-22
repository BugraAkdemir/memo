#ifndef FLUTTER_GTK_CLIPBOARD_LOG_FILTER_H_
#define FLUTTER_GTK_CLIPBOARD_LOG_FILTER_H_

#include <glib.h>

// Flutter's Linux engine implements both Clipboard.getData and
// Clipboard.hasStrings via gtk_clipboard_request_text(), and every mounted
// EditableText (TextField, TextFormField, SelectableText / selectable
// MarkdownBody blocks) calls Clipboard.hasStrings() on mount and on every
// AppLifecycleState.resumed. Because main.cc forces GDK_BACKEND=x11 (XWayland)
// so the desktop mascot gets real always-on-top and a shaped input region, any
// time the X11/XWayland clipboard carries non-UTF-8 data (images/screenshots,
// binary selections, or broken Wayland->XWayland UTF-8 conversions), GTK3 and
// GDK3 emit g_warning() on every concurrent clipboard probe before handing
// NULL cleanly to Flutter's callback. Nothing fails functionally, but every
// window focus or dialog open floods stderr/logs with bursts of identical
// warnings.
//
// Filter ONLY those specific, known-benign GTK3/GDK3 clipboard charset
// conversion warnings (G_LOG_LEVEL_WARNING only) and forward every other
// warning, critical, or error to g_log_default_handler unchanged.
inline bool is_benign_gtk_clipboard_warning(const gchar* log_domain,
                                            const gchar* message) {
  if (log_domain == nullptr || message == nullptr) {
    return false;
  }
  if (g_strcmp0(log_domain, "Gtk") == 0) {
    // gtk/gtkselection.c: "Error converting from %s to %s: %s"
    return g_str_has_prefix(message, "Error converting from ");
  }
  if (g_strcmp0(log_domain, "Gdk") == 0) {
    // gdk/x11/gdkselection-x11.c:
    //   "Error converting selection"
    //   "Error converting selection from STRING: %s"
    //   "Error converting selection from UTF8_STRING"
    //   "Error converting to UTF-8 from '%s': %s"
    //   "Error converting from UTF-8 to '%s': %s"
    return g_str_has_prefix(message, "Error converting selection") ||
           g_str_has_prefix(message, "Error converting to UTF-8 from ") ||
           g_str_has_prefix(message, "Error converting from UTF-8 to ");
  }
  return false;
}

inline void gtk_clipboard_warning_log_handler(const gchar* log_domain,
                                              GLogLevelFlags log_level,
                                              const gchar* message,
                                              gpointer /*user_data*/) {
  if (is_benign_gtk_clipboard_warning(log_domain, message)) {
    return;
  }
  g_log_default_handler(log_domain, log_level, message, nullptr);
}

// Distro GTK3 builds (e.g. Arch/CachyOS gtk3 3.24.x) compile libgdk/libgtk with
// G_LOG_USE_STRUCTURED, so their g_warning() goes through
// g_log_structured_standard() straight to the log *writer* and never reaches
// handlers installed with g_log_set_handler(). Filter at the writer level as
// well; everything else is forwarded to g_log_writer_default() unchanged.
inline GLogWriterOutput gtk_clipboard_warning_log_writer(
    GLogLevelFlags log_level,
    const GLogField* fields,
    gsize n_fields,
    gpointer user_data) {
  if ((log_level & G_LOG_LEVEL_MASK) == G_LOG_LEVEL_WARNING) {
    const gchar* domain = nullptr;
    const gchar* message = nullptr;
    for (gsize i = 0; i < n_fields; i++) {
      if (fields[i].length < 0) {
        // length == -1 marks a NUL-terminated string value.
        if (g_strcmp0(fields[i].key, "GLIB_DOMAIN") == 0) {
          domain = static_cast<const gchar*>(fields[i].value);
        } else if (g_strcmp0(fields[i].key, "MESSAGE") == 0) {
          message = static_cast<const gchar*>(fields[i].value);
        }
      }
    }
    if (is_benign_gtk_clipboard_warning(domain, message)) {
      return G_LOG_WRITER_HANDLED;
    }
  }
  return g_log_writer_default(log_level, fields, n_fields, user_data);
}

inline void install_gtk_clipboard_log_filter() {
  static gboolean installed = FALSE;
  if (installed) {
    return;
  }
  installed = TRUE;
  // Non-structured g_log() callers.
  g_log_set_handler("Gtk", G_LOG_LEVEL_WARNING,
                    gtk_clipboard_warning_log_handler, nullptr);
  g_log_set_handler("Gdk", G_LOG_LEVEL_WARNING,
                    gtk_clipboard_warning_log_handler, nullptr);
  // Structured g_log_structured*() callers. GLib allows a single writer per
  // process; it must be set before anything else installs one.
  g_log_set_writer_func(gtk_clipboard_warning_log_writer, nullptr, nullptr);
}

#endif  // FLUTTER_GTK_CLIPBOARD_LOG_FILTER_H_
