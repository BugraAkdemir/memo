import 'package:flutter/material.dart';
import 'package:flutter_html/flutter_html.dart';
import 'package:flutter_html_table/flutter_html_table.dart';
import 'package:html/dom.dart' as dom;
import 'package:html/parser.dart' as parser;
import 'package:shared_preferences/shared_preferences.dart';
import 'package:url_launcher/url_launcher.dart';

import '../core/l10n.dart';

/// SharedPreferences key: load remote (http/https) mail images without asking.
const mailAlwaysLoadImagesPrefKey = 'mail_always_load_remote_images';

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

// Static Flutter rendering only: no browser, scripts or remote CSS. Remote
// images stay blocked (alt text only) unless [allowRemoteImages] is set by an
// explicit user choice; embedded data: images need no network and always show.
// Keep layout/typography and embedded CSS; links require an explicit user tap.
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

class MailBody extends StatefulWidget {
  const MailBody({super.key, required this.textBody, required this.htmlBody});

  final String textBody;
  final String htmlBody;

  @override
  State<MailBody> createState() => _MailBodyState();
}

class _MailBodyState extends State<MailBody> {
  bool _plain = false;
  bool _showImages = false;
  bool _alwaysImages = false;
  PreparedMailHtml? _prepared;

  @override
  void initState() {
    super.initState();
    _loadImagePreference();
  }

  Future<void> _loadImagePreference() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final always = prefs.getBool(mailAlwaysLoadImagesPrefKey) ?? false;
      if (mounted && always != _alwaysImages) {
        setState(() {
          _alwaysImages = always;
          _prepared = null;
        });
      }
    } catch (_) {}
  }

  Future<void> _setAlwaysImages(bool value) async {
    setState(() {
      _alwaysImages = value;
      _showImages = value;
      _prepared = null;
    });
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setBool(mailAlwaysLoadImagesPrefKey, value);
    } catch (_) {}
  }

  @override
  void didUpdateWidget(covariant MailBody oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.htmlBody != widget.htmlBody) {
      _prepared = null;
      _showImages = false;
    }
  }

  @override
  Widget build(BuildContext context) {
    if (widget.htmlBody.trim().isEmpty) {
      return SelectableText(widget.textBody);
    }
    final loadImages = _showImages || _alwaysImages;
    final prepared = _prepared ??= prepareMailHtmlDetailed(
      widget.htmlBody,
      allowRemoteImages: loadImages,
    );
    final document = prepared.document;
    final small = Theme.of(context).textTheme.bodySmall;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Wrap(
          spacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            TextButton(
              onPressed: () => setState(() => _plain = !_plain),
              child: Text(
                L10n.t(_plain ? 'mail_body_formatted' : 'mail_body_plain'),
              ),
            ),
            if (prepared.hasRemoteImages && !loadImages) ...[
              TextButton.icon(
                icon: const Icon(Icons.image_outlined, size: 18),
                onPressed: () => setState(() {
                  _showImages = true;
                  _prepared = null;
                }),
                label: Text(L10n.t('mail_body_show_images')),
              ),
              TextButton(
                onPressed: () => _setAlwaysImages(true),
                child: Text(L10n.t('mail_body_always_images')),
              ),
            ] else if (prepared.hasRemoteImages && _alwaysImages)
              TextButton(
                onPressed: () => _setAlwaysImages(false),
                child: Text(L10n.t('mail_body_block_images')),
              ),
            Text(
              L10n.t(
                prepared.hasRemoteImages && loadImages
                    ? 'mail_body_images_loaded'
                    : 'mail_body_remote_blocked',
              ),
              style: small,
            ),
          ],
        ),
        if (_plain)
          SelectableText(
            widget.textBody.isNotEmpty
                ? widget.textBody
                : document.body?.text ?? '',
          )
        else
          ColoredBox(
            color: Colors.white,
            child: SelectionArea(
              child: Html.fromDom(
                key: ValueKey(loadImages),
                document: document,
                extensions: [
                  TagExtension(
                    tagsToExtend: const {'img'},
                    builder: (context) => _MailImage(
                      src: context.attributes['src'] ?? '',
                      alt: context.attributes['alt'] ?? '',
                      width: double.tryParse(context.attributes['width'] ?? ''),
                      height: double.tryParse(
                        context.attributes['height'] ?? '',
                      ),
                      allowRemote: loadImages,
                    ),
                  ),
                  TableHtmlExtension(),
                ],
                doNotRenderTheseTags: const {
                  'script',
                  'iframe',
                  'object',
                  'embed',
                },
                style: {
                  'html': Style(color: Colors.black, fontSize: FontSize(14)),
                },
                onLinkTap: (url, attributes, element) async {
                  final uri = safeMailLink(url ?? '');
                  if (uri != null) {
                    await launchUrl(uri, mode: LaunchMode.externalApplication);
                  }
                },
              ),
            ),
          ),
      ],
    );
  }
}

/// Renders one sanitized mail image, scaled down to the available width while
/// keeping its declared aspect ratio (newsletters declare width="600").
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

  @override
  Widget build(BuildContext context) {
    Widget fallback(BuildContext _, Object _, StackTrace? _) =>
        alt.isEmpty ? const SizedBox.shrink() : Text(alt);
    final w = (width ?? 0) > 0 ? width : null;
    final h = (height ?? 0) > 0 ? height : null;
    final bothSized = w != null && h != null;
    Widget image;
    if (isInlineMailImage(src)) {
      final bytes = UriData.parse(src).contentAsBytes();
      image = Image.memory(
        bytes,
        width: bothSized ? null : w,
        height: bothSized ? null : h,
        fit: BoxFit.contain,
        errorBuilder: fallback,
      );
    } else {
      final remote = allowRemote ? remoteMailImage(src) : null;
      if (remote == null) {
        return alt.isEmpty ? const SizedBox.shrink() : Text(alt);
      }
      image = Image.network(
        remote.toString(),
        width: bothSized ? null : w,
        height: bothSized ? null : h,
        fit: BoxFit.contain,
        errorBuilder: fallback,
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
