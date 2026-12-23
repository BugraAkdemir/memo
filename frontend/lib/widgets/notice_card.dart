import 'package:flutter/material.dart';

import '../core/theme.dart';

/// Holds the cards that tell or ask the person something on every screen, one
/// below the other in the top right corner. A child without news renders nothing.
/// Every such card belongs in here: two that place themselves cover each other.
class NoticeStack extends StatelessWidget {
  const NoticeStack({super.key, required this.children});

  final List<Widget> children;

  @override
  Widget build(BuildContext context) => Positioned(
        top: 64,
        left: 12,
        right: 12,
        child: SafeArea(
          child: Align(
            alignment: Alignment.topRight,
            heightFactor: 1,
            child: ConstrainedBox(
              constraints: BoxConstraints(
                maxWidth: 380,
                maxHeight: MediaQuery.sizeOf(context).height * 0.75,
              ),
              child: SingleChildScrollView(
                clipBehavior: Clip.none, // the shadows of the cards
                child: Column(mainAxisSize: MainAxisSize.min, children: children),
              ),
            ),
          ),
        ),
      );
}

/// One such card: it stays until it is answered.
class NoticeCard extends StatelessWidget {
  const NoticeCard({
    super.key,
    required this.icon,
    required this.color,
    required this.title,
    this.lines = const [],
    this.content = const [],
    required this.actions,
  });

  final IconData icon;
  final Color color;
  final String title;
  final List<String> lines;

  /// Shown below [lines], for a card that offers more than its buttons.
  final List<Widget> content;
  final List<Widget> actions;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Material(
        color: Colors.transparent,
        child: Semantics(
          container: true,
          liveRegion: true,
          child: Container(
            padding: const EdgeInsets.fromLTRB(14, 12, 14, 8),
            decoration: BoxDecoration(
              color: c.bgElement,
              borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
              border: Border.all(color: color),
              boxShadow: MemoTheme.shadowLg,
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(icon, size: 20, color: color),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            title,
                            maxLines: 3,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontSize: 14.5,
                              height: 1.3,
                              fontWeight: FontWeight.w600,
                              color: c.textMain,
                            ),
                          ),
                          for (final line in lines) ...[
                            const SizedBox(height: 2),
                            Text(
                              line,
                              maxLines: 4,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(fontSize: 13, color: c.textDim),
                            ),
                          ],
                          ...content,
                        ],
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 6),
                Align(
                  alignment: Alignment.centerRight,
                  child: Wrap(
                    alignment: WrapAlignment.end,
                    spacing: 4,
                    runSpacing: 4,
                    children: actions,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
