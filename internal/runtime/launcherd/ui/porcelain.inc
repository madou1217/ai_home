/* Porcelain bridge for GTK4/WebKitGTK 6.0. Included by main.c after the
 * existing protocol and window lifecycle helpers. No shell or API credentials
 * are exposed to the renderer. */
static void porcelain_eval(LauncherState *st, const char *json) {
  if (!st->porcelain_ready || !st->porcelain_view || !json) return;
  char *script = g_strdup_printf("window.aihLauncher.receive(%s)", json);
  webkit_web_view_evaluate_javascript(WEBKIT_WEB_VIEW(st->porcelain_view),
      script, -1, NULL, NULL, NULL, NULL, NULL);
  g_free(script);
}

static void porcelain_builder_send(LauncherState *st, JsonBuilder *builder) {
  JsonNode *root = json_builder_get_root(builder);
  JsonGenerator *generator = json_generator_new();
  json_generator_set_root(generator, root);
  char *json = json_generator_to_data(generator, NULL);
  porcelain_eval(st, json);
  g_free(json);
  json_node_unref(root);
  g_object_unref(generator);
  g_object_unref(builder);
}

static void porcelain_string(JsonBuilder *b, const char *key, const char *value) {
  json_builder_set_member_name(b, key);
  json_builder_add_string_value(b, value ? value : "");
}

static void porcelain_catalog(LauncherState *st) {
  if (!st->porcelain_ready) return;
  JsonBuilder *b = json_builder_new();
  json_builder_begin_object(b);
  porcelain_string(b, "type", "catalog");
  json_builder_set_member_name(b, "apps");
  json_builder_begin_array(b);
  for (guint i = 0; i < st->apps->len; i++) {
    const AppItem *a = g_ptr_array_index(st->apps, i);
    json_builder_begin_object(b);
    porcelain_string(b, "id", a->id);
    porcelain_string(b, "name", a->name);
    porcelain_string(b, "subtitle", a->subtitle);
    porcelain_string(b, "path", a->path);
    porcelain_string(b, "kind", a->kind);
    json_builder_set_member_name(b, "boost");
    json_builder_add_int_value(b, a->boost);
    json_builder_set_member_name(b, "aliases");
    json_builder_begin_array(b);
    for (gsize j = 0; j < a->alias_count; j++) json_builder_add_string_value(b, a->aliases[j]);
    json_builder_end_array(b);
    json_builder_end_object(b);
  }
  json_builder_end_array(b);
  json_builder_end_object(b);
  porcelain_builder_send(st, b);
}

static void porcelain_status(LauncherState *st, const char *message, gboolean error) {
  if (!st->porcelain_ready) return;
  JsonBuilder *b = json_builder_new();
  json_builder_begin_object(b);
  porcelain_string(b, "type", "status");
  porcelain_string(b, "message", message ? message : "");
  json_builder_set_member_name(b, "error");
  json_builder_add_boolean_value(b, error);
  json_builder_end_object(b);
  porcelain_builder_send(st, b);
}

static const AppItem *porcelain_find_app(LauncherState *st, const char *id) {
  if (!id || !*id) return NULL;
  for (guint i = 0; i < st->apps->len; i++) {
    const AppItem *a = g_ptr_array_index(st->apps, i);
    if (g_strcmp0(id, a->id) == 0) return a;
  }
  return NULL;
}

/* Resolve real themed/file artwork, rather than repainting vendor logos. */
static char *porcelain_icon_path(const char *spec) {
  if (!spec || !*spec) return NULL;
  if (g_path_is_absolute(spec)) return g_file_test(spec, G_FILE_TEST_IS_REGULAR) ? g_strdup(spec) : NULL;
  GdkDisplay *display = gdk_display_get_default();
  if (!display) return NULL;
  GtkIconTheme *theme = gtk_icon_theme_get_for_display(display);
  GtkIconPaintable *paintable = gtk_icon_theme_lookup_icon(theme, spec, NULL, 112, 1, GTK_TEXT_DIR_NONE, 0);
  if (!paintable) return NULL;
  GFile *file = gtk_icon_paintable_get_file(paintable);
  char *path = file ? g_file_get_path(file) : NULL;
  if (file) g_object_unref(file);
  g_object_unref(paintable);
  return path;
}

static void porcelain_icon(LauncherState *st, const AppItem *a) {
  char *path = porcelain_icon_path(a->icon);
  if (!path) return;
  char *cached = g_hash_table_lookup(st->porcelain_icons, path);
  if (!cached) {
    GError *error = NULL;
    GdkPixbuf *pixbuf = gdk_pixbuf_new_from_file_at_scale(path, 112, 112, TRUE, &error);
    if (!pixbuf) { g_clear_error(&error); g_free(path); return; }
    gchar *png = NULL;
    gsize size = 0;
    if (gdk_pixbuf_save_to_buffer(pixbuf, &png, &size, "png", &error, NULL)) {
      char *b64 = g_base64_encode((const guchar *)png, size);
      cached = g_strconcat("data:image/png;base64,", b64, NULL);
      g_free(b64);
      if (g_hash_table_size(st->porcelain_icons) >= 256) g_hash_table_remove_all(st->porcelain_icons);
      g_hash_table_insert(st->porcelain_icons, g_strdup(path), cached);
    }
    g_free(png);
    g_clear_error(&error);
    g_object_unref(pixbuf);
  }
  if (cached) {
    JsonBuilder *b = json_builder_new();
    json_builder_begin_object(b);
    porcelain_string(b, "type", "icon");
    porcelain_string(b, "id", a->id);
    porcelain_string(b, "url", cached);
    json_builder_end_object(b);
    porcelain_builder_send(st, b);
  }
  g_free(path);
}

/* Reassert both GTK and DOM focus after the compositor has mapped the window.
 * Calling focus on an unmapped WebView can leave the native focus unset. */
static void porcelain_focus(LauncherState *st) {
  if (!st->porcelain_ready || !st->is_visible || st->shutting_down || st->anim_mode == ANIM_EXIT) return;
  gtk_window_set_focus(GTK_WINDOW(st->window), st->porcelain_view);
  gtk_widget_grab_focus(st->porcelain_view);
  porcelain_eval(st, "{\"type\":\"focus\"}");
}
static gboolean porcelain_focus_after_map(gpointer data) {
  porcelain_focus(data);
  return G_SOURCE_REMOVE;
}
static void porcelain_view_mapped(GtkWidget *widget, gpointer data) {
  (void)widget;
  porcelain_focus(data);
}

static void porcelain_show(LauncherState *st) {
  if (!st->porcelain_ready) return;
  porcelain_catalog(st);
  if (st->restore_visible) {
    st->restore_visible = FALSE;
    JsonBuilder *b = json_builder_new();
    json_builder_begin_object(b);
    porcelain_string(b, "type", "handoff-in");
    porcelain_string(b, "query", st->restore_query);
    json_builder_end_object(b);
    porcelain_builder_send(st, b);
    g_clear_pointer(&st->restore_query, g_free);
  } else {
    porcelain_eval(st, "{\"type\":\"show\",\"layout\":\"focus\"}");
  }
  porcelain_focus(st);
  g_idle_add(porcelain_focus_after_map, st);
}

static void porcelain_try_restore(LauncherState *st) {
  if (st->restore_visible && st->porcelain_ready && st->catalog_loaded)
    launcher_show(st);
}

static void porcelain_report_ready(LauncherState *st) {
  if (st->porcelain_ready && st->catalog_loaded && !st->porcelain_failed && !st->readiness_sent) {
    st->readiness_sent = TRUE;
    write_daemon_line("renderer-ready");
  }
}

static void porcelain_fallback(LauncherState *st, const char *reason) {
  st->porcelain_ready = FALSE;
  st->porcelain_failed = TRUE;
  write_daemon_status(reason);
  stop_animation(st);
  st->is_visible = FALSE;
  gtk_widget_set_visible(st->window, FALSE);
}

static gboolean porcelain_timeout(gpointer user_data) {
  LauncherState *st = user_data;
  if (!st->porcelain_ready && !st->porcelain_failed)
    porcelain_fallback(st, "Porcelain 渲染器或内置字体加载超时");
  return G_SOURCE_REMOVE;
}

static void porcelain_message(WebKitUserContentManager *manager, JSCValue *value, gpointer user_data) {
  (void)manager;
  LauncherState *st = user_data;
  if (st->porcelain_failed || !jsc_value_is_string(value)) return;
  char *json = jsc_value_to_string(value);
  JsonParser *parser = json_parser_new();
  if (!json || !json_parser_load_from_data(parser, json, -1, NULL)) goto done;
  JsonNode *root = json_parser_get_root(parser);
  if (!root || !JSON_NODE_HOLDS_OBJECT(root)) goto done;
  JsonObject *obj = json_node_get_object(root);
  const char *type = json_object_get_string_member_with_default(obj, "type", "");
  if (g_strcmp0(type, "font-error") == 0) {
    porcelain_fallback(st, "Porcelain 内置字体加载失败");
    goto done;
  }
  if (g_strcmp0(type, "ready") == 0) {
    st->porcelain_ready = TRUE;
    gtk_stack_set_visible_child(GTK_STACK(st->porcelain_stack), st->porcelain_view);
    if (st->is_visible) porcelain_show(st);
    else porcelain_try_restore(st);
    porcelain_report_ready(st);
    goto done;
  }
  if (!st->porcelain_ready || st->retiring) goto done;
  if (g_strcmp0(type, "about") == 0 && st->is_visible) {
    const char *root_dir = g_getenv("AIH_PACKAGE_ROOT");
    if (root_dir && g_strcmp0(g_getenv("AIH_LAUNCH_STANDALONE"), "1") == 0) {
      char *entry = g_build_filename(root_dir, "aih-launch", NULL);
      char *args[] = {entry, "--about", NULL};
      gboolean launched = g_spawn_async(NULL, args, NULL, G_SPAWN_DEFAULT, NULL, NULL, NULL, NULL);
      g_free(entry);
      if (launched) goto done;
    }
    const char *version = g_getenv("AIH_LAUNCH_VERSION");
    const char *port = g_getenv("AIH_SERVER_PORT");
    guint64 validated_port = 9527;
    if (port && !g_ascii_string_to_unsigned(port, 10, 1, 65535, &validated_port, NULL)) validated_port = 9527;
    char *url = g_strdup_printf("http://127.0.0.1:%u/ui/server-setup#distribution-update", (guint)validated_port);
    gtk_show_about_dialog(GTK_WINDOW(st->window), "program-name", "AIH Launcher",
      "version", version && *version ? version : "开发构建", "website", url,
      "website-label", "检查 AIH 套件更新", NULL);
    g_free(url);
  } else if (g_strcmp0(type, "query-state") == 0) {
    const char *query = json_object_get_string_member_with_default(obj, "query", "");
    if (strlen(query) <= 2048) {
      g_free(st->porcelain_query);
      st->porcelain_query = g_strdup(query);
    }
  } else if (g_strcmp0(type, "resize") == 0) {
    double width = json_object_get_double_member_with_default(obj, "width", 744);
    double height = json_object_get_double_member_with_default(obj, "height", 556);
    if (isfinite(width) && isfinite(height) && width >= 640 && width <= 750 && height >= 150 && height <= 590) {
      int w = (int)lround(width), h = (int)lround(height);
      st->porcelain_width = w;
      st->porcelain_height = h;
      gtk_widget_set_size_request(st->porcelain_view, w, h);
      gtk_window_set_default_size(GTK_WINDOW(st->window), w, h);
#if LAUNCHER_USE_X11
      if (st->is_visible) { x11_compute_target_position(st); x11_apply_window_position(st, 0, FALSE); }
#endif
    }
  } else if (g_strcmp0(type, "icons") == 0 && json_object_has_member(obj, "ids")) {
    JsonArray *ids = json_object_get_array_member(obj, "ids");
    if (ids && json_array_get_length(ids) <= 16) {
      for (guint i = 0; i < json_array_get_length(ids); i++) {
        const AppItem *a = porcelain_find_app(st, json_array_get_string_element(ids, i));
        if (a) porcelain_icon(st, a);
      }
    }
  } else if (g_strcmp0(type, "open") == 0 && st->is_visible && !st->pending_open_timer_id && st->anim_mode != ANIM_EXIT) {
    const AppItem *a = porcelain_find_app(st, json_object_get_string_member_with_default(obj, "id", ""));
    if (a) open_app_item(st, a);
  } else if (g_strcmp0(type, "close") == 0) {
    launcher_hide(st, TRUE);
  }
done:
  g_object_unref(parser);
  g_free(json);
}

static gboolean porcelain_policy(WebKitWebView *view, WebKitPolicyDecision *decision, WebKitPolicyDecisionType type, gpointer user_data) {
  (void)view;
  LauncherState *st = user_data;
  if (type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION || type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
    WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(decision));
    WebKitURIRequest *request = webkit_navigation_action_get_request(action);
    if (type != WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION ||
        g_strcmp0(webkit_uri_request_get_uri(request), st->porcelain_uri) != 0) {
      webkit_policy_decision_ignore(decision);
      return TRUE;
    }
  }
  return FALSE;
}

static gboolean porcelain_load_failed(WebKitWebView *view, WebKitLoadEvent event, const gchar *uri, GError *error, gpointer user_data) {
  (void)view; (void)event; (void)uri; (void)error;
  porcelain_fallback(user_data, "Porcelain 本地页面加载失败");
  return TRUE;
}

static void porcelain_terminated(WebKitWebView *view, WebKitWebProcessTerminationReason reason, gpointer user_data) {
  (void)view; (void)reason;
  porcelain_fallback(user_data, "Porcelain WebKit 进程退出");
}

static void porcelain_install(LauncherState *st) {
  char *exe = g_file_read_link("/proc/self/exe", NULL);
  if (!exe) { write_daemon_status("无法定位 Porcelain 资源"); return; }
  char *dir = g_path_get_dirname(exe);
  char *file = g_build_filename(dir, "launcher-porcelain", "index.html", NULL);
  st->porcelain_uri = g_filename_to_uri(file, NULL, NULL);
  gboolean exists = g_file_test(file, G_FILE_TEST_IS_REGULAR);
  g_free(file); g_free(dir); g_free(exe);
  if (!exists || !st->porcelain_uri) { write_daemon_status("Porcelain 资源缺失"); return; }

  st->porcelain_icons = g_hash_table_new_full(g_str_hash, g_str_equal, g_free, g_free);
  st->porcelain_width = 744;
  st->porcelain_height = 556;
  st->porcelain_view = webkit_web_view_new();
  gtk_widget_set_focusable(st->porcelain_view, TRUE);
  g_signal_connect(st->porcelain_view, "map", G_CALLBACK(porcelain_view_mapped), st);
  WebKitWebView *web = WEBKIT_WEB_VIEW(st->porcelain_view);
  WebKitSettings *settings = webkit_web_view_get_settings(web);
  webkit_settings_set_javascript_can_open_windows_automatically(settings, FALSE);
  webkit_settings_set_allow_file_access_from_file_urls(settings, TRUE);
  webkit_settings_set_enable_developer_extras(settings, FALSE);
  GdkRGBA transparent = {0, 0, 0, 0};
  webkit_web_view_set_background_color(web, &transparent);
  WebKitUserContentManager *manager = webkit_web_view_get_user_content_manager(web);
  g_signal_connect(manager, "script-message-received::aihLauncher", G_CALLBACK(porcelain_message), st);
  webkit_user_content_manager_register_script_message_handler(manager, "aihLauncher", NULL);
  g_signal_connect(web, "decide-policy", G_CALLBACK(porcelain_policy), st);
  g_signal_connect(web, "load-failed", G_CALLBACK(porcelain_load_failed), st);
  g_signal_connect(web, "web-process-terminated", G_CALLBACK(porcelain_terminated), st);
  gtk_widget_set_size_request(st->porcelain_view, 744, 556);

  /* Legacy widgets are retained internally for bookkeeping; never present them on renderer failure. */
  g_object_ref(st->revealer);
  gtk_window_set_child(GTK_WINDOW(st->window), NULL);
  st->porcelain_stack = gtk_stack_new();
  gtk_stack_set_hhomogeneous(GTK_STACK(st->porcelain_stack), FALSE);
  gtk_stack_set_vhomogeneous(GTK_STACK(st->porcelain_stack), FALSE);
  gtk_stack_add_named(GTK_STACK(st->porcelain_stack), st->revealer, "fallback");
  g_object_unref(st->revealer);
  gtk_stack_add_named(GTK_STACK(st->porcelain_stack), st->porcelain_view, "porcelain");
  gtk_stack_set_visible_child(GTK_STACK(st->porcelain_stack), st->porcelain_view);
  gtk_window_set_child(GTK_WINDOW(st->window), st->porcelain_stack);
  webkit_web_view_load_uri(web, st->porcelain_uri);
  g_timeout_add_seconds(12, porcelain_timeout, st);
}
