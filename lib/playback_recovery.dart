import 'models.dart';

enum PlaybackRecoveryAction { alternative, refresh, stop }

class PlaybackRecovery {
  static const maxAttempts = 3;
  /// 最多先切几条备用线路，必须给「穿透缓存重新取流」留一次机会（0.9.4）。
  ///
  /// 红果一集常带 6~10 条清晰度 / 主备线路，全挂在同一份进程内片源缓存上。
  /// 旧实现只要 `hasAlternative` 就一直切备用线路，3 次全耗在同一批坏地址上，
  /// 永远走不到 `refresh`（穿透缓存重取），用户只能退出重进 App 清进程内缓存
  /// 才能恢复 —— 这正是「切集突然某一集卡住、下一集正常、重启就好」的尾巴。
  /// 现在最多先切 2 条，第 3 次固定穿透缓存重新解析；正常集第一次切线路就能
  /// 恢复，完全不受影响。
  static const maxAlternatives = 2;
  int _attempts = 0;
  int _alternatives = 0;
  bool _refreshed = false;

  void reset() {
    _attempts = 0;
    _alternatives = 0;
    _refreshed = false;
  }

  PlaybackRecoveryAction next(PlaybackPlan plan) {
    if (_attempts >= maxAttempts) {
      return PlaybackRecoveryAction.stop;
    }
    if (plan.hasAlternative && _alternatives < maxAlternatives) {
      _attempts++;
      _alternatives++;
      return PlaybackRecoveryAction.alternative;
    }
    if (!_refreshed) {
      _attempts++;
      _refreshed = true;
      return PlaybackRecoveryAction.refresh;
    }
    return PlaybackRecoveryAction.stop;
  }
}

class PlaybackHealth {
  static const stallTimeout = Duration(seconds: 20);
  Duration? _position;
  DateTime? _lastProgress;

  void reset() {
    _position = null;
    _lastProgress = null;
  }

  bool stalled({
    required Duration position,
    required bool playing,
    required bool foreground,
    required DateTime now,
  }) {
    if (!playing || !foreground || position != _position) {
      _position = position;
      _lastProgress = now;
      return false;
    }
    _lastProgress ??= now;
    return now.difference(_lastProgress!) >= stallTimeout;
  }
}
