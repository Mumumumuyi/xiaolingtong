package com.xlt.demo;

import android.app.Activity;
import android.os.Bundle;
import android.text.InputType;
import android.util.Log;
import android.view.GestureDetector;
import android.view.MotionEvent;
import android.view.View;
import android.webkit.WebView;
import android.widget.ArrayAdapter;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.TextView;

/** Target of the end-to-end tests of 小灵通. Every interaction leaves a visible trace. */
public class MainActivity extends Activity {
    private static final String TAG = "XltDemo";
    private TextView status;
    private TextView touches;
    private int count;
    private int downs;
    private int fingers;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        status = text(root, R.id.status, "状态：未登录");
        touches = text(root, R.id.touches, "触摸次数 0");
        EditText name = new EditText(this);
        name.setId(R.id.name);
        name.setHint("用户名");
        name.setSingleLine();
        root.addView(name);
        EditText pwd = new EditText(this);
        pwd.setId(R.id.pwd);
        pwd.setHint("密码");
        pwd.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        root.addView(pwd);
        LinearLayout row = new LinearLayout(this);
        root.addView(row);
        button(row, R.id.login, "登录").setOnClickListener(v -> {
            show("欢迎 " + name.getText() + "，密码 " + pwd.length() + " 位");
            Log.i(TAG, "login ok");
        });
        Button c = button(row, R.id.count, "计数 0");
        c.setOnClickListener(v -> c.setText("计数 " + ++count));
        c.setOnLongClickListener(v -> {
            show("长按了");
            return true;
        });
        button(row, R.id.crash, "闪退").setOnClickListener(v -> {
            throw new IllegalStateException("小灵通测试闪退");
        });
        CheckBox agree = new CheckBox(this);
        agree.setId(R.id.agree);
        agree.setText("同意协议");
        root.addView(agree);

        TextView pad = text(root, R.id.pad, "手势区");
        pad.setBackgroundColor(0xffdde6ff);
        pad.setHeight(300);
        GestureDetector g = new GestureDetector(this, new GestureDetector.SimpleOnGestureListener() {
            @Override
            public boolean onDown(MotionEvent e) {
                return true;
            }

            @Override
            public boolean onDoubleTap(MotionEvent e) {
                show("双击了");
                return true;
            }

            @Override
            public boolean onFling(MotionEvent a, MotionEvent e, float vx, float vy) {
                show(Math.abs(vx) > Math.abs(vy) ? (vx > 0 ? "右滑" : "左滑") : (vy > 0 ? "下滑" : "上滑"));
                return true;
            }
        });
        pad.setOnTouchListener((v, e) -> {
            fingers = Math.max(fingers, e.getPointerCount());
            if (e.getActionMasked() == MotionEvent.ACTION_UP) {
                if (fingers > 1) {
                    show(fingers + " 指手势");
                }
                fingers = 0;
            }
            return g.onTouchEvent(e);
        });

        WebView web = new WebView(this);
        web.setId(R.id.web);
        WebView.setWebContentsDebuggingEnabled(true);
        web.getSettings().setJavaScriptEnabled(true);
        web.loadDataWithBaseURL("http://xlt.test/", "<title>测试网页</title><input placeholder='网页输入框' oninput=\"o.textContent='网页收到：'+value\">"
                + "<p id=o>网页内容</p>", "text/html", "utf-8", null);
        root.addView(web, new LinearLayout.LayoutParams(-1, 260));

        ListView list = new ListView(this);
        list.setId(R.id.list);
        String[] items = new String[80];
        for (int i = 0; i < items.length; i++) {
            items[i] = "条目 " + (i + 1);
        }
        list.setAdapter(new ArrayAdapter<>(this, android.R.layout.simple_list_item_1, items));
        list.setOnItemClickListener((p, v, i, id) -> show("选了条目 " + (i + 1)));
        root.addView(list, new LinearLayout.LayoutParams(-1, 0, 1));
        setContentView(root);
        if (getIntent().getData() != null) {
            show("链接 " + getIntent().getData());
        }
    }

    @Override
    protected void onNewIntent(android.content.Intent i) {
        super.onNewIntent(i);
        if (i.getData() != null) {
            show("链接 " + i.getData());
        }
    }

    @Override
    public boolean dispatchTouchEvent(MotionEvent e) {
        if (e.getActionMasked() == MotionEvent.ACTION_DOWN) {
            touches.setText("触摸次数 " + ++downs);
        }
        return super.dispatchTouchEvent(e);
    }

    private void show(String s) {
        status.setText("状态：" + s);
        Log.i(TAG, s);
    }

    private TextView text(LinearLayout p, int id, String s) {
        TextView t = new TextView(this);
        t.setId(id);
        t.setText(s);
        t.setTextSize(16);
        t.setPadding(24, 8, 24, 8);
        p.addView(t);
        return t;
    }

    private Button button(LinearLayout p, int id, String s) {
        Button b = new Button(this);
        b.setId(id);
        b.setText(s);
        p.addView(b, new LinearLayout.LayoutParams(0, -2, 1));
        return b;
    }
}
