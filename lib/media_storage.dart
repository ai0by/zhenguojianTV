import 'dart:io' show Platform;

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

/// 公共媒体目录（0.8.46）。
///
/// Android 10 起是分区存储：App 不申请权限只能写自己的沙箱目录
/// （`/data/user/0/<包名>/files`），那个路径文件管理器根本看不到 ——
/// 用户反馈"下载的内容找不到"就是这么来的。
///
/// 要落到文件管理器/相册能看到的公共目录，规范做法是 MediaStore；但
/// MediaStore 只给 `content://` URI，Go 核心那边是 `os.OpenFile` 分片下载 +
/// 断点续传 + 合并，没法直接往 URI 里写。所以这里走另一条合规路径：申请
/// 「所有文件访问权限」（Android 11+ 的 `MANAGE_EXTERNAL_STORAGE`，
/// Android 10 及以下退化成 `WRITE_EXTERNAL_STORAGE`），拿到后直接写
/// `Movies/zhenguojian-downloads`。
///
/// 走 `MainActivity` 的 `duanju/device` 通道，不引入第三方依赖。
class MediaStorage {
  const MediaStorage._();

  static const channel = MethodChannel('duanju/device');
  static const _timeout = Duration(seconds: 2);

  /// 单元测试环境直接短路，避免 `Future.timeout` 留下未清理的计时器。
  static bool get _testing => Platform.environment['FLUTTER_TEST'] == 'true';

  static bool get _android =>
      !kIsWeb && defaultTargetPlatform == TargetPlatform.android;

  /// 读公共媒体目录状态。非 Android / 测试环境返回 `null`。
  static Future<MediaStorageInfo?> status() async {
    if (_testing || !_android) return null;
    try {
      final value = await channel
          .invokeMethod<Map<Object?, Object?>>('mediaStorage')
          .timeout(_timeout, onTimeout: () => null);
      if (value == null) return null;
      return MediaStorageInfo(
        directory: value['directory'] as String? ?? '',
        target: value['target'] as String? ?? '',
        granted: value['granted'] as bool? ?? false,
      );
    } on PlatformException {
      return null;
    } on MissingPluginException {
      return null;
    }
  }

  /// 申请权限：Android 11+ 打开「所有文件访问权限」设置页，Android 10 及以下
  /// 弹系统运行时授权框。返回是否成功发起（用户是否真给了要回来再 [status]）。
  static Future<bool> request() async {
    if (_testing || !_android) return false;
    try {
      final ok = await channel
          .invokeMethod<bool>('requestMediaStorage')
          .timeout(_timeout, onTimeout: () => false);
      return ok ?? false;
    } on PlatformException {
      return false;
    } on MissingPluginException {
      return false;
    }
  }
}

/// 公共媒体目录信息。
class MediaStorageInfo {
  const MediaStorageInfo({
    required this.directory,
    required this.target,
    required this.granted,
  });

  /// 公共媒体根目录（如 `/storage/emulated/0/Movies`），传给 `moveDownloads`。
  final String directory;

  /// 应用最终落盘目录（`<directory>/zhenguojian-downloads`），只用于展示。
  final String target;

  /// 是否已经拿到写这个目录的权限。
  final bool granted;
}
