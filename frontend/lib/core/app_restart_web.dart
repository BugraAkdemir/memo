import 'package:web/web.dart' as web;

/// Web: a page reload is the restart — the tab can't be "quit".
void restartApp() => web.window.location.reload();

/// Web: a page cannot restart the server that served it, so this is the same
/// reload. Never stop the backend before calling it: nothing would start it
/// again (see FullRestartDialog).
void requestFullRestart() => web.window.location.reload();
