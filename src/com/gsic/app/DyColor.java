package com.gsic.app;

import android.content.Context;
import android.content.res.Configuration;
import android.os.Build;

/**
 * Material You 动态取色（Android 12/API 31+ 读系统壁纸色）。
 * API 31 以下用静态回退色，保证 Android 11 照常显示。
 * 颜色名对应系统 tonal palette：system_accent1_* / system_neutral1_*。
 */
public class DyColor {

    public static boolean supported() {
        return Build.VERSION.SDK_INT >= 31;
    }

    public static boolean isDark(Context ctx) {
        // v4.07 夜间模式可手动改、默认夜间：设置项说了算，不跟系统。
        // true=夜间（默认），false=日间；设置不存在时默认夜间。
        try {
            return SettingRegistry.getBool(ctx, "ui.night_mode", true);
        } catch (Exception e) {
            int night = ctx.getResources().getConfiguration().uiMode
                    & Configuration.UI_MODE_NIGHT_MASK;
            return night == Configuration.UI_MODE_NIGHT_YES;
        }
    }

    private static int sys(Context ctx, String name, int fallback) {
        if (!supported()) return fallback;
        try {
            int id = ctx.getResources().getIdentifier(name, "color", "android");
            if (id == 0) return fallback;
            return ctx.getColor(id);
        } catch (Exception e) {
            return fallback;
        }
    }

    /** 主色：按钮、选中态、用户气泡 */
    public static int primary(Context ctx) {
        return sys(ctx, "system_accent1_600", 0xFF1E88E5);
    }

    /** 主色上的文字 */
    public static int onPrimary(Context ctx) {
        return sys(ctx, "system_accent1_0", 0xFFFFFFFF);
    }

    /** 主色浅底：输入栏、次级气泡 */
    public static int primaryContainer(Context ctx) {
        boolean dark = isDark(ctx);
        return sys(ctx, dark ? "system_accent1_800" : "system_accent1_100",
                dark ? 0xFF0D47A1 : 0xFFD2E7FA);
    }

    /** 卡片底 */
    public static int surface(Context ctx) {
        boolean dark = isDark(ctx);
        return sys(ctx, dark ? "system_neutral1_900" : "system_neutral1_50",
                dark ? 0xFF1C1B1F : 0xFFFDFCFF);
    }

    /** 输入框、灰泡底 */
    public static int surfaceVariant(Context ctx) {
        boolean dark = isDark(ctx);
        return sys(ctx, dark ? "system_neutral2_800" : "system_neutral1_100",
                dark ? 0xFF2D2C31 : 0xFFF1F3F4);
    }

    /** 分割线/描边 */
    public static int outline(Context ctx) {
        boolean dark = isDark(ctx);
        return sys(ctx, dark ? "system_neutral2_700" : "system_neutral1_200",
                dark ? 0xFF44464A : 0xFFE0E0E0);
    }

    /** 主文字 */
    public static int onSurface(Context ctx) {
        boolean dark = isDark(ctx);
        return sys(ctx, dark ? "system_neutral1_100" : "system_neutral1_900",
                dark ? 0xFFE6E1E5 : 0xFF1C1B1F);
    }

    /** 次级文字 */
    public static int onSurfaceVariant(Context ctx) {
        return sys(ctx, "system_neutral2_500", 0xFF777777);
    }

    // v4.43 Apple HIG 语义色（color.md System colors）：
    // 按角色命名、深浅双变体，不硬编码单一外观值。
    /** 分组背景：页面底（systemGroupedBackground） */
    public static int groupedBackground(Context ctx) {
        return isDark(ctx) ? 0xFF000000 : 0xFFF2F2F7;
    }

    /** 次级分组背景：卡片底（secondarySystemGroupedBackground） */
    public static int secondaryGroupedBackground(Context ctx) {
        return isDark(ctx) ? 0xFF1C1C1E : 0xFFFFFFFF;
    }

    /** 主标签文字（label） */
    public static int label(Context ctx) {
        return isDark(ctx) ? 0xFFFFFFFF : 0xFF000000;
    }

    /** 次级标签文字（secondaryLabel，约 60% 不透明） */
    public static int secondaryLabel(Context ctx) {
        return isDark(ctx) ? 0x99EBEBF5 : 0x993C3C43;
    }

    /** 分隔线（separator，半透明发丝线） */
    public static int separator(Context ctx) {
        return isDark(ctx) ? 0x99545458 : 0x493C3C43;
    }

    // v4.45 iOS 27 Liquid Glass 精修：玻璃只用于控件/导航层
    // （liquid-glass.md The two layers；materials.md Liquid Glass）。
    // 透明度滑杆（设置-外观-Liquid Glass）：0=超清，100=全着色，
    // 默认 50 中点；存 SettingRegistry ui.glass_alpha。
    public static int glassAlpha(Context ctx) {
        try {
            int v = SettingRegistry.getInt(ctx, "ui.glass_alpha", 50);
            return Math.max(0, Math.min(100, v));
        } catch (Exception e) { return 50; }
    }

    /** 玻璃底色：随滑杆在超清与全着色间插值（磨砂感靠不透明度近似） */
    public static int glassColor(Context ctx) {
        boolean dark = isDark(ctx);
        int base = dark ? 0x1C1C1E : 0xF2F2F7;
        int a = 90 + (glassAlpha(ctx) * 165 / 100); // 90..255
        return (a << 24) | base;
    }

    /** 玻璃描边：深色描边 + 高光边缘，与背景分离（iOS 27 精修） */
    public static int glassStroke(Context ctx) {
        return isDark(ctx) ? 0x66FFFFFF : 0x33000000;
    }

    /** iOS 设置式彩色图标底（color.md System colors） */
    public static int iconTint(int idx) {
        int[] pal = {0xFF007AFF, 0xFF34C759, 0xFFFF9500, 0xFFAF52DE,
                0xFFFF3B30, 0xFF5AC8FA, 0xFF5856D6, 0xFFFF2D55,
                0xFF8E8E93, 0xFF00C7BE};
        return pal[Math.abs(idx) % pal.length];
    }

    /** 系统蓝（systemBlue）：主操作与选中态 */
    public static int systemBlue(Context ctx) {
        return isDark(ctx) ? 0xFF0A84FF : 0xFF007AFF;
    }
}
