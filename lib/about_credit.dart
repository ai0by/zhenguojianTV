import 'dart:async';

import 'package:flutter/material.dart';
import 'package:url_launcher/url_launcher.dart';

/// 「关于」对话框里的作者信息条目（0.2.30 新增）。
///
/// 需求（用户原话）：
/// "在关于里加入原作者和我的名字，名字蓝色点击能跳转对应的 github 页面，要说清身份。"
///
/// 展示形式：`名字（身份）`，名字为蓝色可点击，点击用系统浏览器打开对应链接。
///
/// 0.9.3：支持长按 [holdDuration]（3 秒）触发 [onLongPress]（关于页彩蛋）。
class AboutCredit extends StatefulWidget {
  const AboutCredit({
    super.key,
    required this.name,
    required this.role,
    required this.url,
    this.onLongPress,
  });

  /// 显示的名字（蓝色、可点击）。
  final String name;

  /// 身份说明（如"开源项目 guoapp3 原作者"）。
  final String role;

  /// 点击后打开的地址。
  final String url;

  /// 长按 [holdDuration] 后触发（为空则不监听长按）。
  final VoidCallback? onLongPress;

  /// 彩蛋的长按时长。
  static const holdDuration = Duration(seconds: 3);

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

  /// 用系统浏览器打开链接。
  ///
  /// 说明：失败时给出轻提示，避免"点了没反应"。
  /// `mode: LaunchMode.externalApplication` 强制走外部浏览器，
  /// 不用应用内 WebView（本应用无 WebView 依赖）。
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

  @override
  Widget build(BuildContext context) {
    final linkColor = Theme.of(context).colorScheme.primary;
    final credit = Align(
      alignment: Alignment.centerLeft,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 2),
        child: Wrap(
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            InkWell(
              key: ValueKey('about-credit-${widget.name}'),
              onTap: () => _open(context),
              // 挂了长按回调时给 InkWell 一个空的 onLongPress：长按后松手
              // 不再被识别成 tap，避免解锁同时把浏览器弹出来。
              onLongPress: widget.onLongPress == null ? null : () {},
              borderRadius: BorderRadius.circular(4),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 2,
                  vertical: 2,
                ),
                child: Text(
                  widget.name,
                  style: TextStyle(
                    color: linkColor,
                    fontWeight: FontWeight.w600,
                    decoration: TextDecoration.underline,
                    decorationColor: linkColor,
                  ),
                ),
              ),
            ),
            Text(
              '（${widget.role}）',
              style: TextStyle(
                color: Theme.of(context).colorScheme.onSurfaceVariant,
              ),
            ),
          ],
        ),
      ),
    );
    if (widget.onLongPress == null) return credit;
    return Listener(
      onPointerDown: (_) => _startHold(),
      onPointerUp: (_) => _cancelHold(),
      onPointerCancel: (_) => _cancelHold(),
      child: credit,
    );
  }
}

/// 只展示仓库名的纯文本条目（0.9.3）：不带链接、不可点击、灰色。
///
/// 关于页只保留「项目仓库」与「作者」两个可点击链接，其它仓库只列名字。
class AboutRepoName extends StatelessWidget {
  const AboutRepoName(this.name, {super.key});

  /// 仓库名，如 `Topkill/guoapp3`。
  final String name;

  @override
  Widget build(BuildContext context) {
    return Align(
      alignment: Alignment.centerLeft,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 2),
        child: Text(
          name,
          style: TextStyle(
            color: Theme.of(context).colorScheme.onSurfaceVariant,
          ),
        ),
      ),
    );
  }
}
