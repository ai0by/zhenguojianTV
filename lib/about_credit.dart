import 'dart:async';

import 'package:flutter/material.dart';
import 'package:url_launcher/url_launcher.dart';

/// 「关于」对话框里的署名条目（0.2.30 新增，0.9.3 改造）。
///
/// 展示形式：`label name`，label 为灰色小字（如 `author : `），name 为蓝色文字。
/// 默认 name 可点击跳转 [url]；传 [onLongPress] 时改为「按钮语义、单击无效果、
/// 长按 5 秒触发」——用于作者彩蛋。
class AboutCredit extends StatefulWidget {
  const AboutCredit({
    super.key,
    required this.name,
    required this.url,
    this.label = '',
    this.labelFontSize = 12,
    this.onLongPress,
  });

  /// 显示的名字（蓝色文字）。
  final String name;

  /// 前缀标签（灰色小字），如 `author : ` / `repository : `。
  final String label;

  /// 标签字号。
  final double labelFontSize;

  /// 点击后打开的地址。
  final String url;

  /// 长按 [holdDuration] 触发（作者彩蛋）。传入后单击不再跳转。
  final VoidCallback? onLongPress;

  /// 彩蛋的长按时长（0.9.3 rc.8 起 5 秒）。
  static const holdDuration = Duration(seconds: 5);

  @override
  State<AboutCredit> createState() => _AboutCreditState();
}

class _AboutCreditState extends State<AboutCredit> {
  Timer? _holdTimer;

  void _startHold() {
    if (widget.onLongPress == null) return;
    _holdTimer?.cancel();
    _holdTimer = Timer(AboutCredit.holdDuration, () {
      _holdTimer = null;
      widget.onLongPress?.call();
    });
  }

  void _cancelHold() {
    _holdTimer?.cancel();
    _holdTimer = null;
  }

  @override
  void dispose() {
    _holdTimer?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final color = Theme.of(context).colorScheme;
    final nameText = Text(
      widget.name,
      style: TextStyle(color: color.primary, fontWeight: FontWeight.w600),
    );
    final row = Align(
      alignment: Alignment.centerLeft,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 3),
        child: Wrap(
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            if (widget.label.isNotEmpty)
              Text(
                widget.label,
                style: TextStyle(
                  color: color.onSurfaceVariant,
                  fontSize: widget.labelFontSize,
                ),
              ),
            if (widget.onLongPress != null)
              // 作者：按钮语义、单击无效果、长按 5 秒触发。
              // 用 Listener + 精确 5 秒 Timer，并且**不监听 onPointerCancel**：
              // 真机上长按文本约 500ms 会弹系统文本选择菜单/放大镜，它发出的
              // pointer cancel 曾把旧实现的 Timer 取消，导致「有反馈却不触发」。
              // SelectionContainer.disabled 同时禁掉系统文本选择，双保险。
              Semantics(
                button: true,
                child: SelectionContainer.disabled(
                  child: Listener(
                    key: ValueKey('about-credit-${widget.name}'),
                    onPointerDown: (_) => _startHold(),
                    onPointerUp: (_) => _cancelHold(),
                    behavior: HitTestBehavior.opaque,
                    child: nameText,
                  ),
                ),
              )
            else
              InkWell(
                key: ValueKey('about-credit-${widget.name}'),
                onTap: () => _open(context),
                borderRadius: BorderRadius.circular(4),
                child: nameText,
              ),
          ],
        ),
      ),
    );
    return row;
  }

  /// 用系统浏览器打开链接。
  Future<void> _open(BuildContext context) async {
    final uri = Uri.tryParse(widget.url);
    final messenger = ScaffoldMessenger.maybeOf(context);
    if (uri == null) {
      messenger?.showSnackBar(const SnackBar(content: Text('链接无效')));
      return;
    }
    try {
      final ok = await launchUrl(uri, mode: LaunchMode.externalApplication);
      if (!ok) {
        messenger?.showSnackBar(const SnackBar(content: Text('未能打开浏览器')));
      }
    } catch (_) {
      messenger?.showSnackBar(const SnackBar(content: Text('未能打开浏览器')));
    }
  }
}

/// 底部「来源仓库」单行小字（0.9.3 rc.8）：灰色、不可点。
class AboutSourceRepos extends StatelessWidget {
  const AboutSourceRepos({super.key, required this.text});

  final String text;

  @override
  Widget build(BuildContext context) {
    return Align(
      alignment: Alignment.centerLeft,
      child: Padding(
        padding: const EdgeInsets.only(top: 10),
        child: Text(
          text,
          key: const ValueKey('about-source-repos'),
          style: TextStyle(
            color: Theme.of(context).colorScheme.onSurfaceVariant,
            fontSize: 11,
          ),
        ),
      ),
    );
  }
}
