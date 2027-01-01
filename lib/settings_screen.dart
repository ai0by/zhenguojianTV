import 'dart:convert';
import 'dart:io';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:path_provider/path_provider.dart';

import 'core_bridge.dart';
import 'app_layout.dart';
import 'app_theme.dart';
import 'background_downloads.dart';
import 'display_mode.dart';
import 'local_store.dart';
import 'media_storage.dart';
import 'playback_cache_screen.dart';
import 'profiles_screen.dart';
import 'app_build.dart';
import 'sources_screen.dart';
import 'signing_config.dart';
import 'widgets.dart';
import 'resource_settings.dart';
import 'resource_settings_screen.dart';
import 'lan_screen.dart';

String storageSize(int bytes) {
  if (bytes < 0) return '暂不可用';
  if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
  if (bytes < 1024 * 1024 * 1024) {
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }
  return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(2)} GB';
}

class SettingsScreen extends StatefulWidget {
  const SettingsScreen({
    super.key,
    required this.repository,
    required this.store,
  });
  final AppRepository repository;
  final LocalStore store;
  @override
  State<SettingsScreen> createState() => _SettingsScreenState();
}

class _SettingsScreenState extends State<SettingsScreen> {
  bool _busy = false;
  String? _message;
  bool _blackholeProxyFallback = false;

  @override
  void initState() {
    super.initState();
    widget.repository.resourceSettings().then((settings) {
      if (mounted) {
        setState(
          () => _blackholeProxyFallback = settings.blackholeProxyFallback,
        );
      }
    }).catchError((_) => const ResourceSettings());
  }

  Future<void> _setBlackholeProxyFallback(bool value) async {
    final settings = await widget.repository.resourceSettings();
    final saved = await widget.repository.saveResourceSettings(
      settings.copyWith(blackholeProxyFallback: value),
    );
    if (mounted) {
      setState(() => _blackholeProxyFallback = saved.blackholeProxyFallback);
    }
  }

  /// 红果取源签名：显示当前档 + 一键从 CDN 拉取新配置（手机 / TV 通用）。
  Future<void> _openSigningSheet() async {
    Map<String, dynamic>? status;
    try {
      status = await widget.repository.hongguoSigningStatus();
    } catch (_) {}
    if (!mounted) return;
    var busy = false;
    String? message;
    await showDialog<void>(
      context: context,
      builder: (dialogContext) => StatefulBuilder(
        builder: (context, setLocal) => AlertDialog(
          title: const Text('红果取源签名'),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('当前档：${status?['name'] ?? '内置默认'}'),
                Text('field21：${status?['medusa21'] ?? '-'}'),
                Text('device_level：${status?['deviceLevel'] ?? '-'}'),
                for (final entry in SigningConfig.statusSummary().entries)
                  Text('${entry.key}：${entry.value}'),
                if (message != null) ...[
                  const SizedBox(height: 8),
                  Text(message!, style: const TextStyle(fontSize: 12)),
                ],
                const SizedBox(height: 12),
                const Text(
                  '上游换签名时点「立即检查」即可从 CDN 拉取新配置并立即生效，'
                  '不需要更新 App。依次尝试 jsDelivr / Fastly / gcore / GitHub。',
                  style: TextStyle(fontSize: 12),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: busy ? null : () => Navigator.pop(dialogContext),
              child: const Text('关闭'),
            ),
            FilledButton(
              onPressed: busy
                  ? null
                  : () async {
                      setLocal(() {
                        busy = true;
                        message = '正在检查…';
                      });
                      final failure =
                          await widget.repository.refreshHongguoSigning();
                      try {
                        status =
                            await widget.repository.hongguoSigningStatus();
                      } catch (_) {}
                      if (!dialogContext.mounted) return;
                      setLocal(() {
                        busy = false;
                        message = failure ?? '已更新并生效';
                      });
                    },
              child: Text(busy ? '检查中…' : '立即检查'),
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _chooseTheme() async {
    final selected = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: const Text('外观主题'),
        children: [
          RadioGroup<String>(
            groupValue: widget.store.themeMode,
            onChanged: (value) => Navigator.pop(context, value),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                for (final mode in ['light', 'dark', 'system'])
                  RadioListTile<String>(
                    value: mode,
                    title: Text(AppTheme.label(mode)),
                    subtitle: mode == 'system'
                        ? const Text('随设备的深色模式自动切换')
                        : null,
                  ),
              ],
            ),
          ),
        ],
      ),
    );
    if (selected != null && mounted) {
      await saveUserChange(context, () => widget.store.setThemeMode(selected));
    }
  }

  /// 0.9.0：黑洞站源改由首页站源弹窗切换，设置页不再有入口，
  /// 原来这里调用的 `_unlockBlackhole` 一并删除。
  Future<void> _backup(bool restore) async {
    setState(() {
      _busy = true;
      _message = null;
    });
    try {
      if (!restore) {
        final content = await widget.store.exportBackup();
        final saved = await FilePicker.saveFile(
          fileName:
              '$appSlug-backup-${DateTime.now().toIso8601String().substring(0, 10)}.json',
          bytes: Uint8List.fromList(utf8.encode(content)),
          mimeType: 'application/json',
        );
        if (saved != null && mounted) setState(() => _message = '备份已保存');
      } else {
        final file = await FilePicker.pickFile(
          type: FileType.custom,
          allowedExtensions: ['json'],
        );
        if (file == null || !mounted) return;
        final size = await file.length();
        if (size == null || size > 8 * 1024 * 1024) {
          throw const FormatException('备份文件过大或无法读取');
        }
        final content = utf8.decode(await file.readAsBytes());
        final data = widget.store.validateBackup(content);
        if (!mounted) return;
        final accepted = await showDialog<bool>(
          context: context,
          builder: (context) => AlertDialog(
            title: const Text('恢复备份？'),
            content: Text(
              '包含 ${(data['profiles'] as List).length} 个用户。将替换本机的用户、追剧、观看记录和偏好设置；已下载视频保留。恢复后使用备份内的管理员密码登录。',
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(context, false),
                child: const Text('取消'),
              ),
              FilledButton(
                onPressed: () => Navigator.pop(context, true),
                child: const Text('恢复'),
              ),
            ],
          ),
        );
        if (accepted != true || !mounted) return;
        await widget.store.importBackup(content);
        if (mounted) Navigator.of(context).popUntil((route) => route.isFirst);
      }
    } catch (error) {
      if (mounted) setState(() => _message = error.toString());
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: widget.store,
    builder: (context, _) => Scaffold(
      appBar: AppBar(
        automaticallyImplyLeading: !AppLayout.isTelevision(context),
        title: const Text('设置与备份')),
      body: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 720),
          child: ListView(
            padding: const EdgeInsets.all(16),
            children: [
              if (!(defaultTargetPlatform == TargetPlatform.android &&
                  !AppLayout.isTelevision(context)))
                ListTile(
                  key: const ValueKey('lan-settings'),
                  leading: const Icon(Icons.devices_rounded),
                  title: const Text('设备互联'),
                  subtitle: const Text('局域网自动同步追剧与推送播放'),
                  trailing: const Icon(Icons.chevron_right_rounded),
                  onTap: () => openLanSync(context),
                ),
              if (widget.repository.supportsSourceManagement)
                ListTile(
                  leading: const Icon(Icons.dns_outlined),
                  title: const Text('站源管理'),
                  subtitle: const Text('独立更新、连接与播放检测'),
                  trailing: const Icon(Icons.chevron_right_rounded),
                  onTap: () => Navigator.push(
                    context,
                    MaterialPageRoute<void>(
                      builder: (_) => SourcesScreen(
                        repository: widget.repository,
                        store: widget.store,
                      ),
                    ),
                  ),
                ),
              ListTile(
                key: const ValueKey('signing-setting'),
                leading: const Icon(Icons.key_outlined),
                title: const Text('红果取源签名'),
                subtitle: const Text('上游换签名时可在此一键更新，无需升级 App'),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: _openSigningSheet,
              ),
              ListTile(
                key: const ValueKey('theme-setting'),
                leading: const Icon(Icons.palette_outlined),
                title: const Text('外观主题'),
                subtitle: Text(AppTheme.label(widget.store.themeMode)),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: _chooseTheme,
              ),
              // 0.8.7：电视版顶部栏去掉后，「界面模式」改从这里切换。
              ListTile(
                key: const ValueKey('display-mode-setting'),
                leading: const Icon(Icons.tv_rounded),
                title: const Text('界面模式'),
                subtitle: Text(displayModeLabel(widget.store.displayMode)),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: () => chooseDisplayMode(context, widget.store),
              ),
              // 电视兼容模式（0.8.3）。
              //
              // 放在主题下面而不是管理员区：这是"这台设备播不出来"的自救开关，
              // 任何用户都可能需要，不该被权限挡住。
              SwitchListTile(
                key: const ValueKey('setting-tv-compat'),
                value: widget.store.tvCompatMode,
                secondary: const Icon(Icons.tv_off_outlined),
                title: const Text('电视兼容模式（关闭硬件解码）'),
                subtitle: const Text(
                  '电视盒子出现"有声音没画面 / 绿屏 / 纯黑"时打开。'
                  '改用软件解码后 1080p 基本无感，4K 会更吃性能。',
                ),
                onChanged: _busy
                    ? null
                    : (value) => saveUserChange(
                        context,
                        () => widget.store.setTvCompatMode(value),
                      ),
              ),
              SwitchListTile(
                key: const ValueKey('setting-blackhole-proxy-fallback'),
                value: _blackholeProxyFallback,
                secondary: const Icon(Icons.alt_route_outlined),
                title: const Text('黑洞站源代理兜底'),
                subtitle: const Text(
                  '默认关闭。开启后仍先走普通地址，全部不通才走代理池重试接口；'
                  '普通站源不走代理，播放与封面不走代理。',
                ),
                onChanged: _busy
                    ? null
                    : (value) => saveUserChange(
                        context,
                        () => _setBlackholeProxyFallback(value),
                      ),
              ),
              // 0.9.0：黑洞站源入口从设置页**移除**，改由首页站源弹窗里
              // 的切换按钮统一处理（普通 ↔ 黑洞互斥作用域）。这里不再留开关。
              ListTile(
                leading: const Icon(Icons.people_outline),
                title: const Text('用户管理'),
                subtitle: Text('当前：${widget.store.profile.name}'),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute<void>(
                    builder: (_) => ProfilesScreen(store: widget.store),
                  ),
                ),
              ),
              if (widget.store.canDownload)
                ListTile(
                  leading: const Icon(Icons.download_outlined),
                  title: const Text('下载偏好'),
                  subtitle: Text(widget.store.downloadPreferences.qualityLabel),
                  trailing: const Icon(Icons.chevron_right_rounded),
                  onTap: () => Navigator.push(
                    context,
                    MaterialPageRoute<void>(
                      builder: (_) =>
                          DownloadPreferencesScreen(store: widget.store),
                    ),
                  ),
                ),
              if (widget.store.canDownload)
                ListTile(
                  leading: const Icon(Icons.folder_outlined),
                  title: const Text('下载目录与空间'),
                  subtitle: const Text('查看下载保存路径、存储用量，可迁移已下载文件'),
                  onTap: () => Navigator.push(
                    context,
                    MaterialPageRoute<void>(
                      builder: (_) => StorageScreen(
                        repository: widget.repository,
                        store: widget.store,
                      ),
                    ),
                  ),
                ),
              // 播放预缓存（0.8.12）：手机和电视共用这一份设置。
              ListTile(
                key: const ValueKey('precache-setting'),
                leading: const Icon(Icons.bolt_rounded),
                title: const Text('播放预缓存'),
                subtitle: Text(
                  widget.store.playbackCachePreferences.enabled
                      ? '预缓存 ${widget.store.playbackCachePreferences.episodeLabel}'
                            ' · 上限 ${widget.store.playbackCachePreferences.limitLabel}'
                      : '已关闭 · 上限 ${widget.store.playbackCachePreferences.limitLabel}',
                ),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute<void>(
                    builder: (_) => PlaybackCacheScreen(
                      repository: widget.repository,
                      store: widget.store,
                    ),
                  ),
                ),
              ),
              if (widget.store.profile.admin) ...[
                ListTile(
                  leading: const Icon(Icons.settings_ethernet_rounded),
                  title: const Text('网络与资源'),
                  subtitle: const Text('代理、目录请求间隔、下载并发与站源目录'),
                  trailing: const Icon(Icons.chevron_right_rounded),
                  onTap: () => Navigator.push(
                    context,
                    MaterialPageRoute<void>(
                      builder: (_) => ResourceSettingsScreen(
                        repository: widget.repository,
                        store: widget.store,
                      ),
                    ),
                  ),
                ),
                SwitchListTile(
                  value: widget.store.autoUpdateCatalog,
                  title: const Text('后台自动更新剧库'),
                  subtitle: const Text(
                    '开启后每 2 小时在后台检查一次新剧（连续没有新剧会延长到 6 小时）；'
                    '关闭后不再自动更新，只在「站源管理」里手动更新。',
                  ),
                  onChanged: _busy
                      ? null
                      : (value) => saveUserChange(
                          context,
                          () => widget.store.setAutoUpdateCatalog(value),
                        ),
                ),
                SwitchListTile(
                  key: const ValueKey('setting-auto-play-mobile'),
                  value: widget.store.autoPlayOnMobile,
                  title: const Text('移动网络下自动播放'),
                  subtitle: const Text(
                    '关闭后，用流量刷剧时不会自动播放，需点一下画面才开始（Wi-Fi 不受影响）；'
                    '开启后与 Wi-Fi 一样，刷到就播。',
                  ),
                  onChanged: _busy
                      ? null
                      : (value) => saveUserChange(
                          context,
                          () => widget.store.setAutoPlayOnMobile(value),
                        ),
                ),
                // Emby 导出（0.8.3）：电视上没有意义，隐藏掉减少误触。
                // 电视只负责播放，导出元数据是电脑/手机上的整理动作。
                if (!AppLayout.isTelevision(context)) ...[
                  SwitchListTile(
                    value: widget.store.autoExport,
                    title: const Text('下载完成后自动导出 Emby'),
                    subtitle: const Text(
                      '在下载目录的 exports 中生成视频和海报 URL 元数据，可将该目录加入 Emby 媒体库。',
                    ),
                    onChanged: _busy
                        ? null
                        : (value) async {
                            try {
                              if (value) {
                                await BackgroundDownloads.ensureStarted();
                              }
                              await widget.store.setAutoExport(value);
                            } catch (error) {
                              if (mounted) {
                                setState(() => _message = error.toString());
                              }
                            }
                          },
                  ),
                  SwitchListTile(
                    value: widget.store.exportPosters,
                    title: const Text('同时导出海报文件'),
                    subtitle: const Text('默认只写海报 URL。源站海报需要解密或外部读取失败时可开启。'),
                    onChanged: _busy
                        ? null
                        : (value) => saveUserChange(
                            context,
                            () => widget.store.setExportPosters(value),
                          ),
                  ),
                ],
                ListTile(
                  leading: const Icon(Icons.backup_outlined),
                  title: const Text('导出配置备份'),
                  subtitle: const Text('包含本地用户、追剧、历史和设置，不含视频文件'),
                  onTap: _busy ? null : () => _backup(false),
                ),
                ListTile(
                  leading: const Icon(Icons.restore),
                  title: const Text('恢复配置备份'),
                  onTap: _busy ? null : () => _backup(true),
                ),
              ],
              if (Platform.isIOS)
                const Padding(
                  padding: EdgeInsets.all(16),
                  child: Text('iOS 下载和媒体处理需要保持应用在前台；切到后台会暂停，回到前台后可继续。'),
                ),
              if (_busy) const LinearProgressIndicator(),
              if (_message != null)
                Padding(
                  padding: const EdgeInsets.all(16),
                  child: SelectableText(_message!),
                ),
            ],
          ),
        ),
      ),
    ),
  );
}

/// 黑洞站源的口令弹窗（0.8.16 / 0.9.0）。
///
/// 0.9.0 起入口从设置页挪到首页站源弹窗的切换按钮上，只在**第一次**
/// 切进黑洞时弹；切回普通、再切回来都不再问。
/// 口令错了就留在弹窗里提示，不关窗、不落盘 —— 关窗只在 [onSubmit]
/// 返回 true 时发生。口令本身是客户端常量（`SourceSite.blackholePassword`），
/// 只用来挡误触，不是安全边界。
class BlackholePasswordDialog extends StatefulWidget {
  const BlackholePasswordDialog({super.key, required this.onSubmit});

  /// 校验并落盘：口令对返回 true。
  final Future<bool> Function(String password) onSubmit;

  @override
  State<BlackholePasswordDialog> createState() =>
      _BlackholePasswordDialogState();
}

class _BlackholePasswordDialogState extends State<BlackholePasswordDialog> {
  final _controller = TextEditingController();
  String? _error;
  bool _checking = false;

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    if (_checking) return;
    setState(() {
      _checking = true;
      _error = null;
    });
    var unlocked = false;
    String? failure;
    try {
      unlocked = await widget.onSubmit(_controller.text);
    } catch (_) {
      // 口令对但落盘失败（存储满 / 权限）时别谎报"口令错"。
      failure = '未能保存，请检查存储空间和权限后重试。';
    }
    if (!mounted) return;
    if (unlocked) {
      Navigator.pop(context, true);
      return;
    }
    setState(() {
      _checking = false;
      _error = failure ?? '口令不正确，请重试';
    });
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('切换到黑洞站源'),
    content: Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        const Text('请输入口令：'),
        const SizedBox(height: 12),
        TextField(
          key: const ValueKey('blackhole-password'),
          controller: _controller,
          autofocus: true,
          obscureText: true,
          enabled: !_checking,
          textInputAction: TextInputAction.done,
          onSubmitted: (_) => _submit(),
          decoration: InputDecoration(
            labelText: '口令',
            border: const OutlineInputBorder(),
            errorText: _error,
          ),
        ),
      ],
    ),
    actions: [
      TextButton(
        onPressed: _checking ? null : () => Navigator.pop(context, false),
        child: const Text('取消'),
      ),
      FilledButton(
        key: const ValueKey('blackhole-submit'),
        onPressed: _checking ? null : _submit,
        child: const Text('切换'),
      ),
    ],
  );
}

class StorageScreen extends StatefulWidget {
  const StorageScreen({
    super.key,
    required this.repository,
    required this.store,
  });
  final AppRepository repository;
  final LocalStore store;
  @override
  State<StorageScreen> createState() => _StorageScreenState();
}

class _StorageScreenState extends State<StorageScreen>
    with WidgetsBindingObserver {
  Map<String, dynamic>? _info;
  MediaStorageInfo? _media;
  String? _error;
  bool _busy = false;

  /// 等用户去系统设置授权公共媒体目录后，回来接着迁的那次目标。
  String? _pendingParent;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _refresh();
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) _resumed();
  }

  /// 从系统「所有文件访问权限」设置页回来后：重新读授权状态，已授权就接着迁。
  Future<void> _resumed() async {
    await _refresh();
    final pending = _pendingParent;
    if (pending == null || !mounted || _busy) return;
    if (_media?.granted ?? false) {
      _pendingParent = null;
      await _moveTo(pending);
    }
  }

  /// 当前下载目录是不是公共存储（`/storage/...`）而不是应用私有目录。
  bool get _isPublicDirectory {
    final directory = _info?['directory'] as String? ?? '';
    return directory.startsWith('/storage/') || directory.startsWith('/sdcard/');
  }

  Future<void> _refresh() async {
    try {
      final info = await widget.repository.storage();
      final media = await MediaStorage.status();
      if (mounted) {
        setState(() {
          _info = info;
          _media = media;
          _error = null;
        });
      }
    } catch (error) {
      if (mounted) setState(() => _error = error.toString());
    }
  }

  Future<void> _move() async {
    String? parent;
    if (Platform.isAndroid || Platform.isIOS) {
      final support = await getApplicationSupportDirectory();
      final directories = <String, String>{support.path: '应用内部存储'};
      if (Platform.isAndroid) {
        // 公共媒体目录（0.8.46）：文件管理器和相册能看到，排在最前面推荐。
        final media = _media ?? await MediaStorage.status();
        if (media != null && media.directory.isNotEmpty) {
          directories[media.directory] = '公共媒体目录（推荐）\n${media.target}';
        }
        final external = await getExternalStorageDirectories() ?? [];
        for (var i = 0; i < external.length; i++) {
          directories[external[i].path] = i == 0
              ? '设备共享存储（应用目录）'
              : 'SD 卡 ${i + 1}（应用目录）';
        }
      } else {
        final documents = await getApplicationDocumentsDirectory();
        directories[documents.path] = '文件 App 可见目录';
      }
      if (!mounted) return;
      parent = await showDialog<String>(
        context: context,
        builder: (context) => SimpleDialog(
          title: const Text('选择下载位置'),
          children: [
            for (final entry in directories.entries)
              SimpleDialogOption(
                onPressed: () => Navigator.pop(context, entry.key),
                child: Text(entry.value),
              ),
          ],
        ),
      );
    } else {
      parent = await FilePicker.getDirectoryPath(dialogTitle: '选择下载保存位置');
    }
    if (parent == null || !mounted) return;
    await _moveTo(parent);
  }

  /// 迁到 [parent]。选的是公共媒体目录但还没授权时，先去授权、回来再接着迁。
  Future<void> _moveTo(String parent) async {
    final media = await MediaStorage.status();
    if (media != null && media.directory == parent && !media.granted) {
      await _askMediaPermission(media);
      return;
    }
    if (!mounted) return;
    final yes = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('迁移已下载内容？'),
        content: Text(
          '将视频、合并成品及导出内容迁移到：\n$parent\n\n下载会先暂停，复制成功后清理旧目录。请保证目标有足够空间，并在完成后继续下载。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('迁移'),
          ),
        ],
      ),
    );
    if (yes != true || !mounted) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.repository.moveDownloads(parent);
      await _refresh();
    } catch (error) {
      if (mounted) setState(() => _error = error.toString());
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// 公共媒体目录要「所有文件访问权限」。这里只负责把用户送去系统授权页，
  /// 授权结果在 [_resumed] 里回来再看 —— 设置页返回时 Activity 会 resume。
  Future<void> _askMediaPermission(MediaStorageInfo media) async {
    final go = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('需要文件访问权限'),
        content: Text(
          '存到公共媒体目录需要「所有文件访问权限」，这样文件管理器和相册才能看到下载的视频：\n\n'
          '${media.target}\n\n'
          '点「去授权」后在系统设置里允许本应用，返回时会自动继续迁移。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('去授权'),
          ),
        ],
      ),
    );
    if (go != true || !mounted) return;
    _pendingParent = media.directory;
    final opened = await MediaStorage.request();
    if (!opened && mounted) {
      _pendingParent = null;
      setState(() => _error = '无法打开授权页面，请到系统设置里手动授予「所有文件访问权限」');
    }
  }

  @override
  Widget build(BuildContext context) => PopScope(
    canPop: !_busy,
    child: Scaffold(
      appBar: AppBar(
        automaticallyImplyLeading: !AppLayout.isTelevision(context),
        title: const Text('下载目录与空间')),
      body: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 720),
          child: ListView(
            padding: const EdgeInsets.all(20),
            children: [
              if (_info != null) ...[
                Text(
                  '已使用 ${storageSize((_info!['bytes'] as num?)?.toInt() ?? 0)}',
                  style: Theme.of(context).textTheme.headlineSmall,
                ),
                const SizedBox(height: 8),
                Text(
                  '剩余 ${storageSize((_info!['free'] as num?)?.toInt() ?? -1)} · ${_info!['files'] ?? 0} 个文件',
                ),
                const SizedBox(height: 24),
                const Text('当前下载目录'),
                const SizedBox(height: 8),
                SelectableText(_info!['directory'] as String? ?? ''),
                TextButton.icon(
                  onPressed: () => Clipboard.setData(
                    ClipboardData(text: _info!['directory'] as String? ?? ''),
                  ),
                  icon: const Icon(Icons.copy),
                  label: const Text('复制路径'),
                ),
                // 0.8.46：下载在应用私有目录时，文件管理器根本看不到。
                // 这里直接给出改存到公共媒体目录（Movies）的入口。
                if (_media != null && !_isPublicDirectory) ...[
                  const SizedBox(height: 12),
                  Container(
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(
                      color: Theme.of(context)
                          .colorScheme
                          .secondaryContainer
                          .withValues(alpha: .55),
                      borderRadius: BorderRadius.circular(10),
                    ),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const Text('当前下载在应用私有目录，文件管理器里看不到。'),
                        const SizedBox(height: 6),
                        Text('可以改存到公共媒体目录：${_media!.target}'),
                        const SizedBox(height: 10),
                        FilledButton.tonal(
                          onPressed: _busy
                              ? null
                              : () => _moveTo(_media!.directory),
                          child: const Text('改存到公共媒体目录'),
                        ),
                      ],
                    ),
                  ),
                ],
                const SizedBox(height: 20),
                const Text('在下载页删除不需要的分集，在本地媒体页删除合并成品或 Emby 导出，可释放空间。'),
              ],
              if (_busy || (_info == null && _error == null))
                const Padding(
                  padding: EdgeInsets.symmetric(vertical: 20),
                  child: LinearProgressIndicator(),
                ),
              if (_busy) const Text('正在迁移，请保持应用运行…'),
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: 16),
                  child: Text(_error!),
                ),
              if (widget.store.profile.admin)
                FilledButton.icon(
                  onPressed: _busy ? null : _move,
                  icon: const Icon(Icons.drive_file_move_outline),
                  label: const Text('更改并迁移目录'),
                ),
              TextButton(
                onPressed: _busy ? null : _refresh,
                child: const Text('刷新用量'),
              ),
            ],
          ),
        ),
      ),
    ),
  );
}
