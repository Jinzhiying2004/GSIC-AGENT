package com.gsic.app;

import android.content.Context;
import org.json.JSONArray;
import org.json.JSONObject;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.util.ArrayList;
import java.util.List;

/**
 * GSIC 通讯消息存储（v4.34）：用户在 App 内输入命令，Muse 通过 /messages 拉取执行，
 * 回复经 /message/reply 写回，App 内显示。
 *
 * 存储：私有目录 chat_messages.json，结构 {"messages": [...], "pending": [...]}
 * - messages：全部历史（最近 200 条）
 * - pending：待 Muse 拉取的用户消息（拉取后清空）
 *
 * 每条消息：{"role": "user"|"assistant", "text": "...", "ts": 毫秒时间戳}
 */
public class ChatMessageStore {
    private static final String FILE_NAME = "chat_messages.json";
    private static final int MAX_HISTORY = 200;
    // v4.42：通讯开关——用户只在需要时打开，关了就不拉消息、不回复
    private static final String PREF_NAME = "gsic_chat";
    private static final String KEY_ENABLED = "chat_enabled";

    private final File file;
    private final Object lock = new Object();
    private final android.content.SharedPreferences prefs;

    public ChatMessageStore(Context ctx) {
        file = new File(ctx.getFilesDir(), FILE_NAME);
        prefs = ctx.getSharedPreferences(PREF_NAME, Context.MODE_PRIVATE);
    }

    /** 通讯是否开启（默认开）。 */
    public boolean isEnabled() {
        return prefs.getBoolean(KEY_ENABLED, true);
    }

    /** 设置通讯开关。 */
    public void setEnabled(boolean enabled) {
        prefs.edit().putBoolean(KEY_ENABLED, enabled).apply();
    }

    private JSONObject load() {
        synchronized (lock) {
            try {
                if (!file.exists()) {
                    JSONObject obj = new JSONObject();
                    obj.put("messages", new JSONArray());
                    obj.put("pending", new JSONArray());
                    return obj;
                }
                FileInputStream fis = new FileInputStream(file);
                byte[] buf = new byte[(int) file.length()];
                int read = fis.read(buf);
                fis.close();
                if (read <= 0) throw new Exception("empty");
                return new JSONObject(new String(buf, 0, read, "UTF-8"));
            } catch (Exception e) {
                try {
                    JSONObject obj = new JSONObject();
                    obj.put("messages", new JSONArray());
                    obj.put("pending", new JSONArray());
                    return obj;
                } catch (Exception ignored) {
                    return null;
                }
            }
        }
    }

    private void save(JSONObject obj) {
        synchronized (lock) {
            try {
                FileOutputStream fos = new FileOutputStream(file);
                fos.write(obj.toString().getBytes("UTF-8"));
                fos.close();
            } catch (Exception ignored) {}
        }
    }

    /** 用户在 App 内发送消息：进历史 + 进待拉取队列 + TA 直推到云端。 */
    public void addUserMessage(String text) {
        if (text == null) return;
        text = text.trim();
        if (text.isEmpty()) return;
        synchronized (lock) {
            JSONObject obj = load();
            if (obj == null) return;
            try {
                JSONObject msg = new JSONObject();
                msg.put("role", "user");
                msg.put("text", text);
                msg.put("ts", System.currentTimeMillis());
                JSONArray messages = obj.getJSONArray("messages");
                messages.put(msg);
                // 截断历史
                while (messages.length() > MAX_HISTORY) messages.remove(0);
                JSONArray pending = obj.getJSONArray("pending");
                pending.put(msg);
                save(obj);
                // v4.42：直推已移除——通讯走 GSIC 自身 HTTP 服务，云端定时任务拉取
                // GET /messages（gsic-chat-poll 定义为每 2 分钟一次，现已归档停用；
                // Issue #9 跟进：此前「5 秒轮询」的说法不实，代码与排期里从无
                // 5 秒循环，特此更正）。
                // 不再需要单独的直推服务（用户 11-30 亲定：通讯加进 GSIC）。
            } catch (Exception ignored) {}
        }
    }

    /** Muse 回复：进历史（不进 pending）。 */
    public void addAssistantMessage(String text) {
        if (text == null) return;
        text = text.trim();
        if (text.isEmpty()) return;
        synchronized (lock) {
            JSONObject obj = load();
            if (obj == null) return;
            try {
                JSONObject msg = new JSONObject();
                msg.put("role", "assistant");
                msg.put("text", text);
                msg.put("ts", System.currentTimeMillis());
                JSONArray messages = obj.getJSONArray("messages");
                messages.put(msg);
                while (messages.length() > MAX_HISTORY) messages.remove(0);
                save(obj);
            } catch (Exception ignored) {}
        }
    }

    /** Muse 拉取待处理的用户消息：返回后清空 pending 队列。 */
    public List<JSONObject> takePendingUserMessages() {
        List<JSONObject> out = new ArrayList<>();
        synchronized (lock) {
            JSONObject obj = load();
            if (obj == null) return out;
            try {
                JSONArray pending = obj.getJSONArray("pending");
                for (int i = 0; i < pending.length(); i++) {
                    out.add(pending.getJSONObject(i));
                }
                obj.put("pending", new JSONArray());
                save(obj);
            } catch (Exception ignored) {}
        }
        return out;
    }

    /** 取最近历史（不清空），供 App 内显示。 */
    public List<JSONObject> getRecentHistory(int count) {
        List<JSONObject> out = new ArrayList<>();
        synchronized (lock) {
            JSONObject obj = load();
            if (obj == null) return out;
            try {
                JSONArray messages = obj.getJSONArray("messages");
                int start = Math.max(0, messages.length() - count);
                for (int i = start; i < messages.length(); i++) {
                    out.add(messages.getJSONObject(i));
                }
            } catch (Exception ignored) {}
        }
        return out;
    }

    /** 待拉取消息数（供状态显示）。 */
    public int pendingCount() {
        synchronized (lock) {
            JSONObject obj = load();
            if (obj == null) return 0;
            try {
                return obj.getJSONArray("pending").length();
            } catch (Exception ignored) {
                return 0;
            }
        }
    }
}
