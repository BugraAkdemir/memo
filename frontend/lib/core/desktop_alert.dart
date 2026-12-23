import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/foundation.dart' show debugPrint;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:tray_manager/tray_manager.dart';
import 'package:window_manager/window_manager.dart';

import '../providers/mascot_provider.dart';
import 'notification_service.dart';
import 'tray_controller.dart' show trayFeatureSupported;

/// Brings something to a person who is not looking at Memo's window right now:
/// it sits in the tray, is minimized, or lies behind other windows. Does nothing
/// while they are looking (the card in the app is enough), on phones (the system
/// has its own alarms there) and in the browser.
final desktopAlertProvider = Provider<DesktopAlert>(DesktopAlert.new);

class DesktopAlert {
  DesktopAlert(this._ref);

  final Ref _ref;

  /// What each source has to say, newest last.
  final Map<String, String> _texts = {};

  /// [key] identifies what this is about, so that it is shown once. The tray
  /// text and the mascot keep it until [source] clears it.
  Future<void> raise({
    required String source,
    required String key,
    required String title,
    required String body,
  }) async {
    if (!trayFeatureSupported || await _inView()) return;
    final text = '$title · $body';
    _texts
      ..remove(source)
      ..[source] = text;
    await _toolTip(text);
    final notified = await NotificationService.showOnDesktop(
      key: key,
      title: title,
      body: body,
      onTap: () => unawaited(_open()),
    );
    final said = await _mascot(text);
    if (notified || said) return;
    // Nothing else can be seen from outside the app (Windows without the
    // mascot): show the window. It does not take the keyboard.
    await _attempt('window', () => windowManager.show(inactive: true));
  }

  /// Takes what [source] said off the tray and the mascot's bubble again.
  Future<void> clear(String source) async {
    if (_texts.remove(source) == null) return;
    final left = _texts.isEmpty ? null : _texts.values.last;
    await _toolTip(left ?? 'Memo');
    await _mascot(left);
  }

  Future<bool> _inView() async {
    try {
      return await windowManager.isVisible() &&
          !await windowManager.isMinimized() &&
          await windowManager.isFocused();
    } catch (e) {
      debugPrint('alert: window state: $e');
      return false;
    }
  }

  Future<void> _open() => _attempt('open', () async {
        await windowManager.show();
        await windowManager.focus();
      });

  Future<void> _toolTip(String text) async {
    if (Platform.isLinux) return; // no tooltip there
    await _attempt(
      'tray',
      () => trayManager.setToolTip(text.length > 100 ? '${text.substring(0, 99)}…' : text),
    );
  }

  Future<bool> _mascot(String? text) async {
    var said = false;
    await _attempt('mascot', () async {
      said = await _ref.read(mascotWindowProvider.notifier).remind(text);
    });
    return said;
  }

  Future<void> _attempt(String what, Future<void> Function() action) async {
    try {
      await action();
    } catch (e) {
      debugPrint('alert: $what: $e');
    }
  }
}
