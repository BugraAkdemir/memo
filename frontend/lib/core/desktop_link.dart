import 'package:flutter/services.dart';

import 'system_install.dart';

/// What a desktop that shows Memo itself hands to Memo's window: the chat it
/// wants to see. `memo gui --chat ID` starts the window with it, or passes it to
/// the one that is open (linux/runner/my_application.cc).
const _channel = MethodChannel('memo/desktop');

const _argument = '--chat=';

String _atStart = '';

/// Reads the arguments of this start.
void readDesktopArguments(List<String> arguments) {
  _atStart = arguments
      .where((a) => a.startsWith(_argument))
      .map((a) => a.substring(_argument.length))
      .firstWhere((id) => id.isNotEmpty, orElse: () => '');
}

/// The chat this start is for, empty when there is none. It is asked for once:
/// afterwards the person decides which chat is open.
String takeChatAtStart() {
  final id = _atStart;
  _atStart = '';
  return id;
}

const _page = 'page:';

/// The page that [id] names, null when it is a chat (`memo gui --page NAME`).
String? desktopPage(String id) =>
    id.startsWith(_page) ? id.substring(_page.length) : null;

/// [open] is called with every chat the desktop wants to see while the window is
/// open. Null when nobody listens any more.
void onChatFromDesktop(Future<void> Function(String id)? open) {
  if (!partOfSystem) return;
  _channel.setMethodCallHandler(open == null
      ? null
      : (call) async {
          final id = call.arguments;
          if (call.method == 'openChat' && id is String && id.isNotEmpty) {
            await open(id);
          }
        });
}
