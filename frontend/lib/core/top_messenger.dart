import 'package:flutter/material.dart';

/// Which ScaffoldMessenger a message for the whole app belongs to.
///
/// A SnackBar lives in a Scaffold, and a modal dialog lies above the app's own
/// one: a message shown there while Settings is open sits behind the window, so
/// a switch that failed jumped back for no visible reason. A window that covers
/// the app and has a messenger of its own registers it here while it is open.
class TopMessenger {
  static final _open = <GlobalKey<ScaffoldMessengerState>>[];

  static void add(GlobalKey<ScaffoldMessengerState> key) => _open.add(key);

  static void remove(GlobalKey<ScaffoldMessengerState> key) =>
      _open.remove(key);

  /// The messenger of the topmost open window, or the one around [context].
  static ScaffoldMessengerState of(BuildContext context) {
    for (final key in _open.reversed) {
      final state = key.currentState;
      if (state != null) return state;
    }
    return ScaffoldMessenger.of(context);
  }
}
