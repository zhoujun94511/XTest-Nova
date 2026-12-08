package com.xtest.nova.discovery;

import android.app.Activity;
import android.content.Intent;
import android.os.Bundle;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

// Ordinary navigation and an unreachable-by-shell leaf keep the discovery
// measurement independent of test-engine selectors and directed fault starts.
public class LibraryActivity extends Activity {
    private LinearLayout content;

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setFitsSystemWindows(true);
        setContentView(content);
        populate();
    }

    protected void populate() {
        title("Library");
        button("January", () -> open(Archive.class));
        button("February", () -> open(Archive.class));
        button("Projects", () -> open(Folder.class));
    }

    protected void title(String text) {
        TextView title = new TextView(this);
        title.setText(text);
        title.setTextSize(24);
        content.addView(title);
    }

    protected void button(String text, Runnable action) {
        Button button = new Button(this);
        button.setText(text);
        button.setOnClickListener(v -> action.run());
        content.addView(button);
    }

    protected void open(Class<? extends Activity> destination) {
        startActivity(new Intent(this, destination));
    }

    public static final class Archive extends LibraryActivity {
        @Override protected void populate() { title("Archive"); }
    }

    public static final class Folder extends LibraryActivity {
        @Override protected void populate() {
            title("Projects");
            button("Reports", () -> open(Record.class));
        }
    }

    public static final class Record extends LibraryActivity {
        @Override protected void populate() {
            title("Reports");
            button("Open record", this::openRecord);
        }

        private void openRecord() {
            if (DiscoveryBuild.FIXED) {
                title("Record opened");
                return;
            }
            throw new IllegalStateException("discovery-fixture-record");
        }
    }
}
