import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:flutter_html/flutter_html.dart';
import 'package:html/dom.dart' as dom;
import 'package:html/parser.dart' as parser;
import 'package:shared_preferences/shared_preferences.dart';
import 'package:url_launcher/url_launcher.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import 'mail_table_extension.dart';

/// SharedPreferences key: true when the user turned remote mail images off.
/// Remote images, like every mail client, load by default.
const mailBlockRemoteImagesPrefKey = 'mail_block_remote_images';

class PreparedMailHtml {
  const PreparedMailHtml(this.document, {required this.hasRemoteImages});

  final dom.Document document;

  /// True when the source references at least one http(s) image, whether or
  /// not it was allowed through.
  final bool hasRemoteImages;
}

final _dataImage = RegExp(
  r'^data:image/(png|jpe?g|gif|webp|bmp);base64,',
  caseSensitive: false,
);
final _htmlColor = RegExp(r'^(#?[0-9a-fA-F]{3,8}|[a-zA-Z]{3,20})$');
// flutter_html's CSS box cannot resolve percentage sizes (it lays the box out
// at zero width, hiding everything inside), so percentage width/height
// declarations are dropped; table and cell widths are read from attributes.
final _percentSize = RegExp(
  r'(?<![\w-])(?:max-|min-)?(?:width|height)\s*:\s*[^;{}()"]*%[^;{}()"]*(?:;|(?=})|$)',
  caseSensitive: false,
);
final _bareHexColor = RegExp(
  r'^([0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$',
);

/// Returns a usable http(s) URL for a remote image, or null.
Uri? remoteMailImage(String src) {
  var value = src.trim();
  if (value.startsWith('//')) value = 'https:$value';
  final uri = Uri.tryParse(value);
  if (uri == null || !{'https', 'http'}.contains(uri.scheme)) return null;
  return uri.host.isEmpty ? null : uri;
}

bool isInlineMailImage(String src) => _dataImage.hasMatch(src.trim());

// Static Flutter rendering only: no browser, scripts, forms or remote CSS.
// Remote images are fetched only when [allowRemoteImages] is set (the reader
// sets it unless the user blocked them); embedded data: images never touch the
// network and always show. Layout tables, embedded CSS and legacy presentation
// attributes are kept; links require an explicit user tap.
dom.Document prepareMailHtml(String source, {bool allowRemoteImages = false}) =>
    prepareMailHtmlDetailed(
      source,
      allowRemoteImages: allowRemoteImages,
    ).document;

PreparedMailHtml prepareMailHtmlDetailed(
  String source, {
  bool allowRemoteImages = false,
}) {
  final document = parser.parse(source);
  var hasRemoteImages = false;
  const allowed = {
    'html',
    'head',
    'body',
    'style',
    'div',
    'span',
    'p',
    'br',
    'hr',
    'h1',
    'h2',
    'h3',
    'h4',
    'h5',
    'h6',
    'b',
    'strong',
    'i',
    'em',
    'u',
    's',
    'del',
    'small',
    'sub',
    'sup',
    'pre',
    'code',
    'blockquote',
    'ul',
    'ol',
    'li',
    'dl',
    'dt',
    'dd',
    'a',
    'table',
    'thead',
    'tbody',
    'tfoot',
    'tr',
    'th',
    'td',
    'caption',
    'font',
    'center',
  };
  const discard = {
    'script',
    'iframe',
    'object',
    'embed',
    'svg',
    'math',
    'video',
    'audio',
    'source',
    'link',
    'meta',
    'base',
    'input',
    'button',
    'textarea',
    'select',
    'template',
    'noscript',
  };
  const attributes = {
    'id',
    'class',
    'style',
    'href',
    'title',
    'dir',
    'lang',
    'align',
    'width',
    'height',
    'colspan',
    'rowspan',
    'border',
    'cellpadding',
    'cellspacing',
    'bgcolor',
    'color',
    'size',
    'face',
    'start',
    'type',
    'valign',
  };
  for (final element in document.querySelectorAll('*').toList()) {
    final tag = element.localName;
    if (tag == 'img') {
      final src = (element.attributes['src'] ?? '').trim();
      final remote = remoteMailImage(src);
      if (remote != null) hasRemoteImages = true;
      if (isInlineMailImage(src) || (remote != null && allowRemoteImages)) {
        element.attributes.removeWhere(
          (key, value) => !{'alt', 'title', 'width', 'height'}.contains(key),
        );
        element.attributes['src'] = remote?.toString() ?? src;
      } else {
        element.replaceWith(dom.Text(element.attributes['alt'] ?? ''));
      }
    } else if (discard.contains(tag)) {
      element.remove();
    } else if (!allowed.contains(tag)) {
      element.replaceWith(
        dom.Element.tag('div')..nodes.addAll(element.nodes.toList()),
      );
    } else {
      element.attributes.removeWhere((key, value) => !attributes.contains(key));
      // flutter_html ignores the legacy align/valign attributes that table
      // newsletters rely on for centring; translate them to CSS. A table's
      // own align (its position, not its text) is read by the table layout.
      final presentational = StringBuffer();
      final align = element.attributes['align']?.trim().toLowerCase() ?? '';
      if (tag != 'table' &&
          const {'left', 'right', 'center', 'justify'}.contains(align)) {
        presentational.write('text-align: $align; ');
      }
      final valign = element.attributes['valign']?.trim().toLowerCase() ?? '';
      if (const {'top', 'middle', 'bottom'}.contains(valign)) {
        presentational.write('vertical-align: $valign; ');
      }
      final inline = (element.attributes['style'] ?? '').replaceAll(
        _percentSize,
        '',
      );
      if (presentational.isNotEmpty || inline.trim().isNotEmpty) {
        element.attributes['style'] = '$presentational$inline';
      } else {
        element.attributes.remove('style');
      }
      // flutter_html ignores the legacy bgcolor attribute, which newsletters
      // use for dark table cells with white text (invisible on white).
      final bgcolor = element.attributes['bgcolor']?.trim() ?? '';
      if (_htmlColor.hasMatch(bgcolor)) {
        final color = _bareHexColor.hasMatch(bgcolor) ? '#$bgcolor' : bgcolor;
        final style = element.attributes['style'] ?? '';
        element.attributes['style'] = 'background-color: $color; $style';
      }
      final href = element.attributes['href'];
      if (href != null && safeMailLink(href) == null) {
        element.attributes.remove('href');
      }
    }
  }
  // flutter_html 3.0 can throw while visiting valid but unsupported CSS
  // directives (e.g. @media expressions). Validate with its own parser before
  // mounting a selectable render tree; discard only the failing stylesheet.
  for (final style in document.querySelectorAll('style').toList()) {
    style.text = style.text.replaceAll(_percentSize, '');
    try {
      Style.fromCss(style.text, null);
    } catch (_) {
      style.remove();
    }
  }
  return PreparedMailHtml(document, hasRemoteImages: hasRemoteImages);
}

Uri? safeMailLink(String value) {
  final uri = Uri.tryParse(value.trim());
  if (uri == null || !{'https', 'http', 'mailto'}.contains(uri.scheme)) {
    return null;
  }
  if (uri.scheme != 'mailto' && uri.host.isEmpty) return null;
  return uri;
}

/// Rendered mail body: a light "paper" sheet with the sanitized HTML, a
/// formatted / plain text switch and an external image toggle.
class MailBody extends StatefulWidget {
  const MailBody({super.key, required this.textBody, required this.htmlBody});

  final String textBody;
  final String htmlBody;

  @override
  State<MailBody> createState() => _MailBodyState();
}

class _MailBodyState extends State<MailBody> {
  bool _plain = false;
  bool _blockImages = false;
  PreparedMailHtml? _prepared;

  @override
  void initState() {
    super.initState();
    _loadImagePreference();
  }

  Future<void> _loadImagePreference() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final block = prefs.getBool(mailBlockRemoteImagesPrefKey) ?? false;
      if (mounted && block != _blockImages) {
        setState(() {
          _blockImages = block;
          _prepared = null;
        });
      }
    } on Exception {
      // Preferences unavailable: keep the default (images load).
    }
  }

  Future<void> _setBlockImages(bool value) async {
    setState(() {
      _blockImages = value;
      _prepared = null;
    });
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setBool(mailBlockRemoteImagesPrefKey, value);
    } on Exception {
      // Not persisted; the choice still applies to this session.
    }
  }

  @override
  void didUpdateWidget(covariant MailBody oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.htmlBody != widget.htmlBody) _prepared = null;
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final hasHtml = widget.htmlBody.trim().isNotEmpty;
    final prepared = hasHtml
        ? _prepared ??= prepareMailHtmlDetailed(
            widget.htmlBody,
            allowRemoteImages: !_blockImages,
          )
        : null;
    final plainText = widget.textBody.trim().isNotEmpty
        ? widget.textBody
        : prepared?.document.body?.text.trim() ?? '';
    final showPlain = !hasHtml || _plain;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (hasHtml)
          Padding(
            padding: const EdgeInsets.only(bottom: 10),
            child: Wrap(
              spacing: 8,
              runSpacing: 8,
              alignment: WrapAlignment.spaceBetween,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                SegmentedButton<bool>(
                  showSelectedIcon: false,
                  style: const ButtonStyle(
                    visualDensity: VisualDensity.compact,
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  ),
                  segments: [
                    ButtonSegment(
                      value: false,
                      icon: const Icon(Icons.article_outlined, size: 16),
                      label: Text(L10n.t('mail_body_formatted')),
                    ),
                    ButtonSegment(
                      value: true,
                      icon: const Icon(Icons.notes, size: 16),
                      label: Text(L10n.t('mail_body_plain')),
                    ),
                  ],
                  selected: {_plain},
                  onSelectionChanged: (v) => setState(() => _plain = v.first),
                ),
                if (prepared!.hasRemoteImages && !_plain)
                  _blockImages
                      ? TextButton.icon(
                          onPressed: () => _setBlockImages(false),
                          icon: const Icon(Icons.image_outlined, size: 18),
                          label: Text(
                            '${L10n.t('mail_body_remote_blocked')} '
                            '${L10n.t('mail_body_show_images')}',
                          ),
                        )
                      : Tooltip(
                          message: L10n.t('mail_body_images_tip'),
                          child: TextButton.icon(
                            onPressed: () => _setBlockImages(true),
                            style: TextButton.styleFrom(
                              foregroundColor: c.textDim,
                            ),
                            icon: const Icon(
                              Icons.hide_image_outlined,
                              size: 18,
                            ),
                            label: Text(L10n.t('mail_body_block_images')),
                          ),
                        ),
              ],
            ),
          ),
        if (showPlain)
          Container(
            padding: const EdgeInsets.all(16),
            decoration: BoxDecoration(
              color: c.bgElement,
              borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            ),
            child: SelectableText(
              plainText,
              style: TextStyle(fontSize: 14, height: 1.55, color: c.textMain),
            ),
          )
        else
          DecoratedBox(
            decoration: BoxDecoration(
              color: Colors.white,
              borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            ),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 8),
                child: SelectionArea(
                  child: Html.fromDom(
                    key: ValueKey(_blockImages),
                    document: prepared!.document,
                    extensions: [
                      TagExtension(
                        tagsToExtend: const {'img'},
                        builder: (context) => _MailImage(
                          src: context.attributes['src'] ?? '',
                          alt: context.attributes['alt'] ?? '',
                          width: double.tryParse(
                            context.attributes['width'] ?? '',
                          ),
                          height: double.tryParse(
                            context.attributes['height'] ?? '',
                          ),
                          allowRemote: !_blockImages,
                        ),
                      ),
                      const MailTableExtension(),
                    ],
                    doNotRenderTheseTags: const {
                      'script',
                      'iframe',
                      'object',
                      'embed',
                    },
                    style: {
                      'html': Style(
                        color: const Color(0xFF1F1F1F),
                        fontSize: FontSize(14),
                        lineHeight: const LineHeight(1.45),
                      ),
                      'body': Style(margin: Margins.symmetric(horizontal: 8)),
                      'a': Style(color: const Color(0xFF1A56C4)),
                    },
                    onLinkTap: (url, attributes, element) async {
                      final uri = safeMailLink(url ?? '');
                      if (uri != null) {
                        await launchUrl(
                          uri,
                          mode: LaunchMode.externalApplication,
                        );
                      }
                    },
                  ),
                ),
              ),
            ),
          ),
      ],
    );
  }
}

// Decoded data: image bytes, keyed by the URI. Reusing the same Uint8List keeps
// MemoryImage's cache key stable across rebuilds (no re-decode per toggle).
final _inlineImageCache = <String, Uint8List?>{};

Uint8List? _inlineImageBytes(String src) {
  if (_inlineImageCache.containsKey(src)) return _inlineImageCache[src];
  Uint8List? bytes;
  try {
    bytes = UriData.parse(src).contentAsBytes();
  } on FormatException {
    bytes = null; // malformed base64 renders the alt text instead
  }
  if (_inlineImageCache.length >= 64) {
    _inlineImageCache.remove(_inlineImageCache.keys.first);
  }
  return _inlineImageCache[src] = bytes;
}

/// Renders one sanitized mail image, scaled down to the available width while
/// keeping its declared aspect ratio (newsletters declare width="600"). Sizes
/// come from attributes only, so layout never needs intrinsic measurement.
class _MailImage extends StatelessWidget {
  const _MailImage({
    required this.src,
    required this.alt,
    required this.width,
    required this.height,
    required this.allowRemote,
  });

  final String src;
  final String alt;
  final double? width;
  final double? height;
  final bool allowRemote;

  Widget _alt() => alt.isEmpty
      ? const SizedBox.shrink()
      : Text(alt, style: const TextStyle(color: Color(0xFF666666)));

  @override
  Widget build(BuildContext context) {
    final w = (width ?? 0) > 0 ? width : null;
    final h = (height ?? 0) > 0 ? height : null;
    final bothSized = w != null && h != null;
    Widget image;
    if (isInlineMailImage(src)) {
      final bytes = _inlineImageBytes(src);
      if (bytes == null) return _alt();
      image = Image.memory(
        bytes,
        width: bothSized ? null : w,
        height: bothSized ? null : h,
        fit: BoxFit.contain,
        gaplessPlayback: true,
        errorBuilder: (_, _, _) => _alt(),
      );
    } else {
      final remote = allowRemote ? remoteMailImage(src) : null;
      if (remote == null) return _alt();
      image = Image.network(
        remote.toString(),
        width: bothSized ? null : w,
        height: bothSized ? null : h,
        fit: BoxFit.contain,
        gaplessPlayback: true,
        errorBuilder: (_, _, _) => _alt(),
      );
    }
    if (bothSized) {
      image = ConstrainedBox(
        constraints: BoxConstraints(maxWidth: w),
        child: AspectRatio(aspectRatio: w / h, child: image),
      );
    }
    return Semantics(
      label: alt.isEmpty ? null : alt,
      image: true,
      child: image,
    );
  }
}
