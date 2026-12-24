import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/desktop_link.dart';
import 'package:memo_flutter/core/system_install.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('the chat of this start is given once', () {
    readDesktopArguments(['--other', '--chat=', '--chat=a-1', '--chat=b-2']);
    expect(takeChatAtStart(), 'a-1');
    expect(takeChatAtStart(), isEmpty);
    readDesktopArguments(const []);
    expect(takeChatAtStart(), isEmpty);
  });

  test('a page is told from a chat', () {
    readDesktopArguments(['--chat=page:subscriptions']);
    expect(desktopPage(takeChatAtStart()), 'subscriptions');
    expect(desktopPage('a-1'), isNull);
  });

  group('while the window is open', () {
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    const codec = StandardMethodCodec();
    Future<void> send(MethodCall call) => messenger.handlePlatformMessage(
          'memo/desktop',
          codec.encodeMethodCall(call),
          (_) {},
        );

    tearDown(() {
      onChatFromDesktop(null);
      debugPartOfSystem = null;
    });

    test('the desktop opens a chat', () async {
      debugPartOfSystem = true;
      final opened = <String>[];
      onChatFromDesktop((id) async => opened.add(id));
      await send(const MethodCall('openChat', 'a-1'));
      await send(const MethodCall('openChat', ''));
      await send(const MethodCall('openChat', 7));
      await send(const MethodCall('somethingElse', 'b-2'));
      expect(opened, ['a-1']);
      onChatFromDesktop(null);
      await send(const MethodCall('openChat', 'c-3'));
      expect(opened, ['a-1']);
    });

    test('nobody else listens', () async {
      debugPartOfSystem = false;
      final opened = <String>[];
      onChatFromDesktop((id) async => opened.add(id));
      await send(const MethodCall('openChat', 'a-1'));
      expect(opened, isEmpty);
    });
  });
}
