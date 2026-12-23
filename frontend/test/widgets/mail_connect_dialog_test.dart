import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/widgets/mail_connect_dialogs.dart';

void main() {
  // The button beside the address left it 28 pixels on a phone: people saw a form
  // without a place for their address.
  for (final locale in MemoLocale.values) {
    for (final scale in [1.0, 1.3]) {
      testWidgets(
        'every field has room on a phone, ${locale.name}, text x$scale',
        (tester) async {
          tester.view.physicalSize = const Size(360, 780);
          tester.view.devicePixelRatio = 1;
          addTearDown(tester.view.reset);
          L10n.setLocale(locale);
          await tester.pumpWidget(
            ProviderScope(
              child: MaterialApp(
                home: MediaQuery(
                  data: MediaQueryData(
                    size: const Size(360, 780),
                    textScaler: TextScaler.linear(scale),
                  ),
                  child: const Scaffold(body: MailCustomConnectDialog()),
                ),
              ),
            ),
          );
          final fields = find.byType(TextField);
          expect(fields, findsNWidgets(7));
          for (var i = 0; i < 7; i++) {
            expect(tester.getSize(fields.at(i)).width, greaterThan(200));
          }
          expect(tester.takeException(), isNull);
        },
      );
    }
  }
}
