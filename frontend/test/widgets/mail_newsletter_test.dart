import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/widgets/mail_body.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../fixtures/newsletter_html.dart';

// Regression: flutter_html_table laid every table out with a LayoutBuilder +
// intrinsic grid; nested newsletter tables threw "RenderBox.size accessed in
// _RenderLayoutBuilder.computeDryLayout", flooded the log with hundreds of
// "was not laid out" errors and left the mail blank.
void main() {
  for (final width in [900.0, 360.0]) {
    testWidgets('nested newsletter renders without layout errors at $width', (
      tester,
    ) async {
      SharedPreferences.setMockInitialValues({});
      final errors = <String>[];
      final printed = <String>[];
      final oldOnError = FlutterError.onError;
      final oldPrint = debugPrint;
      FlutterError.onError = (d) => errors.add(d.exceptionAsString());
      debugPrint = (message, {wrapWidth}) => printed.add(message ?? '');
      try {
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: SizedBox(
                width: width,
                child: const SingleChildScrollView(
                  child: MailBody(textBody: '', htmlBody: newsletterHtml),
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
      } finally {
        FlutterError.onError = oldOnError;
        debugPrint = oldPrint;
      }
      expect(errors, isEmpty);
      expect(printed.where((m) => m.contains('65895')), isEmpty);

      for (final text in [
        'Yeni yıldaki zam beklentini paylaş!',
        'Ankete katıl',
        'Yazılım Mühendisi',
        'İç içe',
        'abonelikten çık',
      ]) {
        expect(
          find.textContaining(text, findRichText: true),
          findsWidgets,
          reason: text,
        );
      }
      // Logo, hero, 3 cards and the tracking pixel.
      expect(find.byType(Image), findsNWidgets(6));
      // The 600px container never exceeds the pane or its declared width.
      final hero = tester.getSize(find.byType(AspectRatio).at(1));
      expect(hero.width, lessThanOrEqualTo(width < 600 ? width : 600));
      expect(hero.width / hero.height, closeTo(2, 0.01));

      // bgcolor turned into a real background behind the white headline.
      final backgrounds = tester
          .widgetList<Container>(find.byType(Container))
          .map((c) => c.decoration)
          .whereType<BoxDecoration>()
          .map((d) => d.color)
          .toSet();
      final decorated = tester
          .widgetList<DecoratedBox>(find.byType(DecoratedBox))
          .map((d) => d.decoration)
          .whereType<BoxDecoration>()
          .map((d) => d.color)
          .toSet();
      expect({...backgrounds, ...decorated}, contains(const Color(0xFF1B1464)));
    });
  }
}
