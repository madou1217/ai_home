/* Native tray transports, with a Porcelain GTK card. Prefer XEmbed when a
 * desktop owns the tray selection: it forwards real left/right clicks.
 * Otherwise use StatusNotifier. Hosts that
 * insist on rendering DBusMenu get the same two functional actions. */
static const char *tray_xml =
  "<node><interface name='org.kde.StatusNotifierItem'>"
  "<method name='Activate'><arg type='i' direction='in'/><arg type='i' direction='in'/></method>"
  "<method name='SecondaryActivate'><arg type='i' direction='in'/><arg type='i' direction='in'/></method>"
  "<method name='ContextMenu'><arg type='i' direction='in'/><arg type='i' direction='in'/></method>"
  "<method name='Scroll'><arg type='i' direction='in'/><arg type='s' direction='in'/></method>"
  "<property name='Category' type='s' access='read'/><property name='Id' type='s' access='read'/>"
  "<property name='Title' type='s' access='read'/><property name='Status' type='s' access='read'/>"
  "<property name='WindowId' type='u' access='read'/><property name='IconName' type='s' access='read'/>"
  "<property name='IconPixmap' type='a(iiay)' access='read'/><property name='AttentionIconName' type='s' access='read'/>"
  "<property name='OverlayIconName' type='s' access='read'/><property name='ToolTip' type='(sa(iiay)ss)' access='read'/>"
  "<property name='ItemIsMenu' type='b' access='read'/><property name='Menu' type='o' access='read'/>"
  "</interface><interface name='com.canonical.dbusmenu'>"
  "<property name='Version' type='u' access='read'/><property name='TextDirection' type='s' access='read'/>"
  "<property name='Status' type='s' access='read'/><property name='IconThemePath' type='as' access='read'/>"
  "<method name='GetLayout'><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='as' direction='in'/><arg type='u' direction='out'/><arg type='(ia{sv}av)' direction='out'/></method>"
  "<method name='GetGroupProperties'><arg type='ai' direction='in'/><arg type='as' direction='in'/><arg type='a(ia{sv})' direction='out'/></method>"
  "<method name='GetProperty'><arg type='i' direction='in'/><arg type='s' direction='in'/><arg type='v' direction='out'/></method>"
  "<method name='Event'><arg type='i' direction='in'/><arg type='s' direction='in'/><arg type='v' direction='in'/><arg type='u' direction='in'/></method>"
  "<method name='EventGroup'><arg type='a(isvu)' direction='in'/><arg type='ai' direction='out'/></method>"
  "<method name='AboutToShow'><arg type='i' direction='in'/><arg type='b' direction='out'/></method>"
  "<signal name='LayoutUpdated'><arg type='u'/><arg type='i'/></signal>"
  "</interface></node>";

static void tray_hide(LauncherState *st) {
  if(st->tray_focus_check){g_source_remove(st->tray_focus_check);st->tray_focus_check=0;}
  if (st->tray_window) gtk_widget_set_visible(st->tray_window,FALSE);
}
static void tray_show(LauncherState *st,int x,int y);
static void tray_action(LauncherState *st, int id) {
  tray_hide(st);
  if (id==1) launcher_show(st);
  else if (id==2) launcher_quit(st,TRUE);
  else if (id==3) tray_show(st,0,0);
}
static void tray_open_clicked(GtkButton *b,gpointer data){(void)b;tray_action(data,1);}
static void tray_quit_clicked(GtkButton *b,gpointer data){(void)b;tray_action(data,2);}
static gboolean tray_escape(GtkEventControllerKey *c,guint key,guint code,GdkModifierType mods,gpointer data){
  (void)c;(void)code;(void)mods;
  LauncherState *st=data;
  if(key==GDK_KEY_Escape){tray_hide(st);return TRUE;}
  if(key==GDK_KEY_Up||key==GDK_KEY_Down){
    GtkWidget *focused=gtk_window_get_focus(GTK_WINDOW(st->tray_window));
    gtk_widget_grab_focus(focused==st->tray_open_row?st->tray_quit_row:st->tray_open_row);
    return TRUE;
  }
  return FALSE;
}
static gboolean tray_check_focus(gpointer data){
  LauncherState *st=data;st->tray_focus_check=0;
  if(st->tray_window&&gtk_widget_get_visible(st->tray_window)&&!gtk_window_is_active(GTK_WINDOW(st->tray_window)))tray_hide(st);
  return G_SOURCE_REMOVE;
}
static void tray_active(GObject *obj,GParamSpec *ps,gpointer data){
  (void)ps;LauncherState *st=data;
  if(!gtk_widget_get_visible(GTK_WIDGET(obj)))return;
  if(st->tray_focus_check){g_source_remove(st->tray_focus_check);st->tray_focus_check=0;}
  if(!gtk_window_is_active(GTK_WINDOW(obj))){
    if(g_get_monotonic_time()-st->tray_shown_us>250000)tray_hide(st);
    else st->tray_focus_check=g_timeout_add(250,tray_check_focus,st);
  }
}
static GdkPixbuf *launcher_brand_icon(void) {
  static GdkPixbuf *icon;
  static gboolean loaded;
  if (!loaded) {
    loaded = TRUE;
    char *exe = g_file_read_link("/proc/self/exe", NULL);
    if (exe) {
      char *dir = g_path_get_dirname(exe);
      char *file = g_build_filename(dir, "launcher-porcelain", "app-icon.png", NULL);
      icon = gdk_pixbuf_new_from_file(file, NULL);
      g_free(file); g_free(dir); g_free(exe);
    }
  }
  return icon;
}

static void tray_brand_draw(GtkDrawingArea *area, cairo_t *cr, int width, int height, gpointer data) {
  (void)area; (void)data;
  GdkPixbuf *icon = launcher_brand_icon();
  if (!icon) return;
  cairo_save(cr);
  cairo_scale(cr, (double)width / gdk_pixbuf_get_width(icon), (double)height / gdk_pixbuf_get_height(icon));
  gdk_cairo_set_source_pixbuf(cr, icon, 0, 0);
  cairo_pattern_set_filter(cairo_get_source(cr), CAIRO_FILTER_BEST);
  cairo_paint(cr);
  cairo_restore(cr);
}

static void apply_launcher_icon(GtkWidget *window, gpointer data) {
  (void)data;
  GdkSurface *surface = gtk_native_get_surface(GTK_NATIVE(window));
  GdkPixbuf *icon = launcher_brand_icon();
  if (!icon || !GDK_IS_TOPLEVEL(surface)) return;
  GdkTexture *texture = gdk_texture_new_for_pixbuf(icon);
  GList *icons = g_list_append(NULL, texture);
  gdk_toplevel_set_icon_list(GDK_TOPLEVEL(surface), icons);
  g_list_free(icons);
  g_object_unref(texture);
}

typedef enum {TRAY_ICON_SEARCH,TRAY_ICON_QUIT} TrayIcon;
static void tray_icon_draw(GtkDrawingArea *area,cairo_t *cr,int width,int height,gpointer data){
  GdkRGBA color;gtk_widget_get_color(GTK_WIDGET(area),&color);
  gdk_cairo_set_source_rgba(cr,&color);
  // GTK already applies the display scale. Keep paths in 16 logical pixels.
  cairo_scale(cr,width/16.0,height/16.0);
  cairo_set_line_width(cr,1.5);cairo_set_line_cap(cr,CAIRO_LINE_CAP_ROUND);cairo_set_line_join(cr,CAIRO_LINE_JOIN_ROUND);
  if(GPOINTER_TO_INT(data)==TRAY_ICON_SEARCH){
    cairo_arc(cr,6.75,6.75,4.25,0,2*G_PI);
    cairo_move_to(cr,9.9,9.9);cairo_line_to(cr,13.75,13.75);
  }else{
    cairo_move_to(cr,6,2.5);cairo_line_to(cr,2.5,2.5);cairo_line_to(cr,2.5,13.5);cairo_line_to(cr,6,13.5);
    cairo_move_to(cr,6.5,8);cairo_line_to(cr,14,8);
    cairo_move_to(cr,11,5);cairo_line_to(cr,14,8);cairo_line_to(cr,11,11);
  }
  cairo_stroke(cr);
}
static GtkWidget *tray_row(const char *title,TrayIcon icon,const char *shortcut,GCallback callback,LauncherState *st){
  GtkWidget *button=gtk_button_new(),*row=gtk_box_new(GTK_ORIENTATION_HORIZONTAL,8);
  gtk_widget_add_css_class(button,"aih-tray-row");
  if(!shortcut)gtk_widget_add_css_class(button,"aih-tray-quit");
  GtkWidget *image=gtk_drawing_area_new();
  gtk_drawing_area_set_content_width(GTK_DRAWING_AREA(image),16);gtk_drawing_area_set_content_height(GTK_DRAWING_AREA(image),16);
  gtk_widget_set_valign(image,GTK_ALIGN_CENTER);
  gtk_drawing_area_set_draw_func(GTK_DRAWING_AREA(image),tray_icon_draw,GINT_TO_POINTER(icon),NULL);
  gtk_widget_add_css_class(image,"aih-tray-icon");
  gtk_box_append(GTK_BOX(row),image);
  GtkWidget *label=gtk_label_new(title);gtk_label_set_xalign(GTK_LABEL(label),0);
  gtk_widget_set_hexpand(label,TRUE);gtk_box_append(GTK_BOX(row),label);
  if(shortcut){GtkWidget *hint=gtk_label_new(shortcut);gtk_widget_add_css_class(hint,"aih-tray-shortcut");gtk_box_append(GTK_BOX(row),hint);}
  gtk_button_set_child(GTK_BUTTON(button),row);
  gtk_widget_set_cursor_from_name(button,"pointer");
  g_signal_connect(button,"clicked",callback,st);return button;
}
static void tray_show(LauncherState *st,int x,int y){
  if(st->shutting_down||st->retiring)return;
  if(st->tray_window&&gtk_widget_get_visible(st->tray_window)){tray_hide(st);return;}
  if(!st->tray_window){
    GtkCssProvider *css=gtk_css_provider_new();
    gtk_css_provider_load_from_string(css,
      "window.aih-tray {background:transparent;box-shadow:none;}"
      ".aih-tray-card {background:#f8f9fb;border:1px solid #dcdfe5;border-radius:13px;padding:8px;color:#181d25;font-family:'Inter','Noto Sans CJK SC',sans-serif;font-size:14px;}"
      ".aih-tray-header {padding:8px 8px 16px 8px;font-weight:600;font-size:15px;}"
      ".aih-tray-card separator {background:#dcdfe5;min-height:1px;margin:0 0 4px 0;}"
      "button.aih-tray-row {background:transparent;background-image:none;border:0;box-shadow:none;border-radius:8px;padding:0 10px;color:#181d25;min-height:48px;}"
      "button.aih-tray-row.aih-tray-quit {min-height:42px;}"
      "button.aih-tray-row:hover,button.aih-tray-row:focus-visible {background:#e8eef7;}button.aih-tray-row:focus-visible {outline:1px solid #849cbe;outline-offset:-1px;}"
      "button.aih-tray-row:active {background:#dae4f2;}"
      ".aih-tray-icon {color:#4e6383;} .aih-tray-shortcut {color:#626973;font-size:12px;}");
    gtk_style_context_add_provider_for_display(gdk_display_get_default(),GTK_STYLE_PROVIDER(css),GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
    g_object_unref(css);
    st->tray_window=gtk_application_window_new(st->app);
    gtk_widget_add_css_class(st->tray_window,"aih-tray");
    gtk_window_set_title(GTK_WINDOW(st->tray_window),"AI Home Launch menu");
    gtk_window_set_decorated(GTK_WINDOW(st->tray_window),FALSE);
    gtk_window_set_resizable(GTK_WINDOW(st->tray_window),FALSE);
    gtk_window_set_hide_on_close(GTK_WINDOW(st->tray_window),TRUE);
    gtk_window_set_default_size(GTK_WINDOW(st->tray_window),260,184);
    GtkWidget *card=gtk_box_new(GTK_ORIENTATION_VERTICAL,4);
    gtk_widget_add_css_class(card,"aih-tray-card");
    GtkWidget *header=gtk_box_new(GTK_ORIENTATION_HORIZONTAL,9);
    gtk_widget_add_css_class(header,"aih-tray-header");
    GtkWidget *brand=gtk_drawing_area_new();
    gtk_drawing_area_set_content_width(GTK_DRAWING_AREA(brand),26);gtk_drawing_area_set_content_height(GTK_DRAWING_AREA(brand),26);
    gtk_drawing_area_set_draw_func(GTK_DRAWING_AREA(brand),tray_brand_draw,NULL,NULL);
    gtk_box_append(GTK_BOX(header),brand);gtk_box_append(GTK_BOX(header),gtk_label_new("AI Home Launch"));
    gtk_box_append(GTK_BOX(card),header);gtk_box_append(GTK_BOX(card),gtk_separator_new(GTK_ORIENTATION_HORIZONTAL));
    const char *shortcut=st->gnome_binding?"Ctrl+Alt+Space":"未注册";
#if LAUNCHER_USE_X11
    if(!st->gnome_binding && st->x11_grabbed)shortcut="Alt+Space";
#endif
    char *binding=st->gnome_binding?g_settings_get_string(st->gnome_binding,"binding"):NULL;
    if(binding&&g_strcmp0(binding,"<Alt>space")==0)shortcut="Alt+Space";
    st->tray_open_row=tray_row("打开启动器",TRAY_ICON_SEARCH,shortcut,G_CALLBACK(tray_open_clicked),st);
    gtk_box_append(GTK_BOX(card),st->tray_open_row);
    g_free(binding);
    gtk_box_append(GTK_BOX(card),gtk_separator_new(GTK_ORIENTATION_HORIZONTAL));
    st->tray_quit_row=tray_row("退出 AIH 桌面助手",TRAY_ICON_QUIT,NULL,G_CALLBACK(tray_quit_clicked),st);
    gtk_box_append(GTK_BOX(card),st->tray_quit_row);
    gtk_window_set_child(GTK_WINDOW(st->tray_window),card);
    GtkEventController *keys=gtk_event_controller_key_new();
    g_signal_connect(keys,"key-pressed",G_CALLBACK(tray_escape),st);gtk_widget_add_controller(st->tray_window,keys);
    g_signal_connect(st->tray_window,"notify::is-active",G_CALLBACK(tray_active),st);
  }
  st->tray_shown_us=g_get_monotonic_time();
  gtk_window_present(GTK_WINDOW(st->tray_window));
  gtk_widget_grab_focus(st->tray_open_row);
#if LAUNCHER_USE_X11
  GdkSurface *surface=gtk_native_get_surface(GTK_NATIVE(st->tray_window));
  if(surface&&GDK_IS_X11_SURFACE(surface)){
    GdkDisplay *display=gdk_surface_get_display(surface);
    GdkMonitor *monitor=gdk_display_get_monitor_at_surface(display,surface);
    GdkRectangle area={0,0,1920,1080};
    if(monitor)gdk_monitor_get_geometry(monitor,&area);
    int scale=MAX(1,gdk_surface_get_scale_factor(surface)),w=260,h=184;
    int ax=x/scale,ay=y/scale;
    // Select the monitor containing the actual tray anchor, not the last
    // monitor of the transient window. X11 coordinates are root pixels.
    GListModel *monitors=gdk_display_get_monitors(display);
    for(guint i=0;i<g_list_model_get_n_items(monitors);i++){
      GdkMonitor *m=g_list_model_get_item(monitors,i);
      GdkRectangle r;gdk_monitor_get_geometry(m,&r);
      gboolean inside=ax>=r.x&&ax<r.x+r.width&&ay>=r.y&&ay<r.y+r.height;
      g_object_unref(m);
      if(inside){area=r;break;}
    }
    if(x<=0&&y<=0){ax=area.x+area.width-16;ay=area.y+16;}
    int tx=CLAMP(ax-w+16,area.x+4,MAX(area.x+4,area.x+area.width-w-4));
    int ty=CLAMP(ay>area.y+area.height/2?ay-h-10:ay+10,area.y+4,MAX(area.y+4,area.y+area.height-h-4));
    Display *dpy=gdk_x11_display_get_xdisplay(display);
    Window xid=gdk_x11_surface_get_xid(surface);
    XMoveWindow(dpy,xid,tx*scale,ty*scale);
    Window root=DefaultRootWindow(dpy);
    XEvent ev;memset(&ev,0,sizeof(ev));
    ev.xclient.type=ClientMessage;ev.xclient.window=xid;ev.xclient.format=32;
    ev.xclient.message_type=XInternAtom(dpy,"_NET_WM_STATE",False);
    ev.xclient.data.l[0]=1;
    ev.xclient.data.l[1]=XInternAtom(dpy,"_NET_WM_STATE_ABOVE",False);
    ev.xclient.data.l[2]=XInternAtom(dpy,"_NET_WM_STATE_SKIP_TASKBAR",False);
    XSendEvent(dpy,root,False,SubstructureRedirectMask|SubstructureNotifyMask,&ev);
    ev.xclient.message_type=XInternAtom(dpy,"_NET_ACTIVE_WINDOW",False);
    ev.xclient.data.l[0]=1;ev.xclient.data.l[1]=CurrentTime;ev.xclient.data.l[2]=0;
    XSendEvent(dpy,root,False,SubstructureRedirectMask|SubstructureNotifyMask,&ev);
    XRaiseWindow(dpy,xid);XFlush(dpy);
  }
#else
  (void)x;(void)y;
#endif
}
static GVariant *tray_pixmap(void){
  GVariantBuilder b;g_variant_builder_init(&b,G_VARIANT_TYPE("a(iiay)"));
  cairo_surface_t *s=cairo_image_surface_create(CAIRO_FORMAT_ARGB32,26,26);
  cairo_t *cr=cairo_create(s);tray_brand_draw(NULL,cr,26,26,NULL);cairo_destroy(cr);cairo_surface_flush(s);
  guint8 argb[26*26*4];guint8 *p=cairo_image_surface_get_data(s);int stride=cairo_image_surface_get_stride(s);
  for(int y=0;y<26;y++)for(int x=0;x<26;x++){guint32 n;memcpy(&n,p+y*stride+x*4,4);int i=(y*26+x)*4;argb[i]=n>>24;argb[i+1]=n>>16;argb[i+2]=n>>8;argb[i+3]=n;}
  g_variant_builder_add(&b,"(ii@ay)",26,26,g_variant_new_fixed_array(G_VARIANT_TYPE_BYTE,argb,sizeof(argb),1));
  cairo_surface_destroy(s);return g_variant_builder_end(&b);
}
static GVariant *tray_menu_props(int id){
  GVariantBuilder b;g_variant_builder_init(&b,G_VARIANT_TYPE("a{sv}"));
  if(id==0)g_variant_builder_add(&b,"{sv}","children-display",g_variant_new_string("submenu"));
  else if(id==1||id==2||id==3){
    g_variant_builder_add(&b,"{sv}","label",g_variant_new_string(id==1?"打开启动器":id==2?"退出 AIH 桌面助手":"打开 AI Home Launch 面板"));
    g_variant_builder_add(&b,"{sv}","enabled",g_variant_new_boolean(TRUE));
    g_variant_builder_add(&b,"{sv}","visible",g_variant_new_boolean(TRUE));
  }
  return g_variant_builder_end(&b);
}
static GVariant *tray_menu_layout(int id,int depth){
  GVariantBuilder b;g_variant_builder_init(&b,G_VARIANT_TYPE("av"));
  if(id==0&&depth!=0){g_variant_builder_add(&b,"v",tray_menu_layout(3,0));g_variant_builder_add(&b,"v",tray_menu_layout(1,0));g_variant_builder_add(&b,"v",tray_menu_layout(2,0));}
  return g_variant_new("(i@a{sv}@av)",id,tray_menu_props(id),g_variant_builder_end(&b));
}
static GVariant *tray_property(GDBusConnection *c,const gchar *sender,const gchar *path,const gchar *iface,const gchar *prop,GError **error,gpointer data){
  (void)c;(void)sender;(void)path;(void)error;(void)data;
  if(g_strcmp0(iface,"com.canonical.dbusmenu")==0){
    if(g_str_equal(prop,"Version"))return g_variant_new_uint32(3);
    if(g_str_equal(prop,"TextDirection"))return g_variant_new_string("ltr");
    if(g_str_equal(prop,"IconThemePath"))return g_variant_new_strv(NULL,0);
    return g_variant_new_string("normal");
  }
  if(g_str_equal(prop,"Category"))return g_variant_new_string("ApplicationStatus");
  if(g_str_equal(prop,"Id"))return g_variant_new_string("aih-launch");
  if(g_str_equal(prop,"Title"))return g_variant_new_string("AI Home Launch");
  if(g_str_equal(prop,"Status"))return g_variant_new_string("Active");
  if(g_str_equal(prop,"WindowId"))return g_variant_new_uint32(0);
  if(g_str_equal(prop,"ItemIsMenu"))return g_variant_new_boolean(FALSE);
  if(g_str_equal(prop,"Menu"))return g_variant_new_object_path("/Menu");
  if(g_str_equal(prop,"IconPixmap"))return tray_pixmap();
  if(g_str_equal(prop,"ToolTip"))return g_variant_new("(s@a(iiay)ss)","",tray_pixmap(),"AI Home Launch","打开启动器");
  return g_variant_new_string("");
}
static void tray_method(GDBusConnection *c,const gchar *sender,const gchar *path,const gchar *iface,const gchar *method,GVariant *params,GDBusMethodInvocation *inv,gpointer data){
  (void)c;(void)sender;(void)path;LauncherState *st=data;
  if(g_str_equal(iface,"org.kde.StatusNotifierItem")){
    if(!g_str_equal(method,"Scroll")){int x,y;g_variant_get(params,"(ii)",&x,&y);tray_show(st,x,y);}
    g_dbus_method_invocation_return_value(inv,NULL);return;
  }
  if(g_str_equal(method,"GetLayout")){
    gint id,depth;g_variant_get_child(params,0,"i",&id);g_variant_get_child(params,1,"i",&depth);
    g_dbus_method_invocation_return_value(inv,g_variant_new("(u@(ia{sv}av))",1,tray_menu_layout(id,depth)));
  }else if(g_str_equal(method,"GetGroupProperties")){
    GVariant *ids=g_variant_get_child_value(params,0);GVariantIter iter;int id;
    GVariantBuilder b;g_variant_builder_init(&b,G_VARIANT_TYPE("a(ia{sv})"));g_variant_iter_init(&iter,ids);
    while(g_variant_iter_next(&iter,"i",&id))g_variant_builder_add(&b,"(i@a{sv})",id,tray_menu_props(id));
    g_variant_unref(ids);g_dbus_method_invocation_return_value(inv,g_variant_new("(@a(ia{sv}))",g_variant_builder_end(&b)));
  }else if(g_str_equal(method,"GetProperty")){
    gint id;const char *name;g_variant_get(params,"(i&s)",&id,&name);
    GVariant *props=g_variant_ref_sink(tray_menu_props(id)),*v=g_variant_lookup_value(props,name,NULL);
    g_dbus_method_invocation_return_value(inv,g_variant_new("(v)",v?v:g_variant_new_string("")));if(v)g_variant_unref(v);g_variant_unref(props);
  }else if(g_str_equal(method,"AboutToShow"))g_dbus_method_invocation_return_value(inv,g_variant_new("(b)",FALSE));
  else if(g_str_equal(method,"Event")||g_str_equal(method,"EventGroup")){
    int id=0;
    if(g_str_equal(method,"Event")){
      const char *event;g_variant_get_child(params,0,"i",&id);g_variant_get_child(params,1,"&s",&event);
      if(!g_str_equal(event,"clicked"))id=0;
      g_dbus_method_invocation_return_value(inv,NULL);
    }else{
      GVariant *events=g_variant_get_child_value(params,0);GVariantIter it;GVariant *v;g_variant_iter_init(&it,events);
      while((v=g_variant_iter_next_value(&it))){const char *event;int n;g_variant_get_child(v,0,"i",&n);g_variant_get_child(v,1,"&s",&event);if(g_str_equal(event,"clicked"))id=n;g_variant_unref(v);}
      g_variant_unref(events);g_dbus_method_invocation_return_value(inv,g_variant_new("(@ai)",g_variant_new_array(G_VARIANT_TYPE_INT32,NULL,0)));
    }
    if(id)tray_action(st,id);
  }else g_dbus_method_invocation_return_dbus_error(inv,"org.freedesktop.DBus.Error.UnknownMethod","Unknown menu operation");
}
static const GDBusInterfaceVTable tray_vtable={.method_call=tray_method,.get_property=tray_property};
static void tray_watcher(GDBusConnection *c,const gchar *name,const gchar *owner,gpointer data){
  (void)owner;(void)data;
  g_dbus_connection_call(c,name,"/StatusNotifierWatcher","org.kde.StatusNotifierWatcher","RegisterStatusNotifierItem",g_variant_new("(s)","/StatusNotifierItem"),NULL,G_DBUS_CALL_FLAGS_NONE,3000,NULL,NULL,NULL);
}
static void tray_sni_setup(LauncherState *st){
  if(st->tray_bus)return;
  GError *error=NULL;
  st->tray_bus=g_bus_get_sync(G_BUS_TYPE_SESSION,NULL,&error);
  if(!st->tray_bus){g_clear_error(&error);return;}
  st->tray_node=g_dbus_node_info_new_for_xml(tray_xml,&error);
  if(!st->tray_node){g_clear_error(&error);return;}
  st->tray_item_id=g_dbus_connection_register_object(st->tray_bus,"/StatusNotifierItem",st->tray_node->interfaces[0],&tray_vtable,st,NULL,&error);
  g_clear_error(&error);
  st->tray_menu_id=g_dbus_connection_register_object(st->tray_bus,"/Menu",st->tray_node->interfaces[1],&tray_vtable,st,NULL,&error);
  g_clear_error(&error);
  if(st->tray_item_id)st->tray_watch=g_bus_watch_name_on_connection(st->tray_bus,"org.kde.StatusNotifierWatcher",G_BUS_NAME_WATCHER_FLAGS_NONE,tray_watcher,NULL,st,NULL);
}
#if LAUNCHER_USE_X11
#include <cairo-xlib.h>
#include <X11/Xutil.h>

static int tray_xerror(Display *display,XErrorEvent *event){(void)display;(void)event;return 0;}

static void tray_xdraw(LauncherState *st){
  if(!st->tray_xdisplay||!st->tray_xwindow)return;
  Display *d=st->tray_xdisplay;
  XWindowAttributes a;
  XErrorHandler prev=XSetErrorHandler(tray_xerror);
  if(XGetWindowAttributes(d,st->tray_xwindow,&a)&&a.width>0&&a.height>0){
    XClearWindow(d,st->tray_xwindow);
    cairo_surface_t *s=cairo_xlib_surface_create(d,st->tray_xwindow,a.visual,a.width,a.height);
    cairo_t *cr=cairo_create(s);
    int size=MIN(a.width,a.height);
    cairo_translate(cr,(a.width-size)/2.0,(a.height-size)/2.0);
    tray_brand_draw(NULL,cr,size,size,NULL);
    cairo_destroy(cr);cairo_surface_destroy(s);
  }
  XSync(d,False);XSetErrorHandler(prev);
}

static void tray_xstop(LauncherState *st){
  if(st->tray_xsource){g_source_remove(st->tray_xsource);st->tray_xsource=0;}
  if(st->tray_xcheck){g_source_remove(st->tray_xcheck);st->tray_xcheck=0;}
  if(st->tray_xdisplay){
    XErrorHandler prev=XSetErrorHandler(tray_xerror);
    if(st->tray_xwindow)XDestroyWindow(st->tray_xdisplay,st->tray_xwindow);
    XSync(st->tray_xdisplay,False);XSetErrorHandler(prev);
    XCloseDisplay(st->tray_xdisplay);
  }
  st->tray_xdisplay=NULL;st->tray_xwindow=0;st->tray_xmanager=0;st->tray_xembedded=FALSE;
}

static gboolean tray_xio(gint fd,GIOCondition cond,gpointer data){
  (void)fd;LauncherState *st=data;
  if(!st->tray_xdisplay)return G_SOURCE_REMOVE;
  if(cond&(G_IO_HUP|G_IO_ERR)){
    st->tray_xsource=0;tray_xstop(st);tray_sni_setup(st);return G_SOURCE_REMOVE;
  }
  while(XPending(st->tray_xdisplay)){
    XEvent e;XNextEvent(st->tray_xdisplay,&e);
    if(e.type==ReparentNotify&&e.xreparent.window==st->tray_xwindow){
      st->tray_xembedded=e.xreparent.parent!=DefaultRootWindow(st->tray_xdisplay);
      if(st->tray_xembedded)tray_xdraw(st);
    }else if(e.type==ClientMessage&&e.xclient.window==st->tray_xwindow&&
             e.xclient.message_type==XInternAtom(st->tray_xdisplay,"_XEMBED",False)&&e.xclient.data.l[1]==0){
      st->tray_xembedded=TRUE;tray_xdraw(st);
    }else if(e.type==Expose||e.type==ConfigureNotify){
      tray_xdraw(st);
    }else if(e.type==ButtonRelease&&(e.xbutton.button==Button1||e.xbutton.button==Button3||e.xbutton.button==Button2)){
      int x=e.xbutton.x_root,y=e.xbutton.y_root;
      XWindowAttributes a;Window child;
      if(XGetWindowAttributes(st->tray_xdisplay,st->tray_xwindow,&a))
        XTranslateCoordinates(st->tray_xdisplay,st->tray_xwindow,DefaultRootWindow(st->tray_xdisplay),a.width/2,a.height/2,&x,&y,&child);
      tray_show(st,x,y);
    }else if(e.type==DestroyNotify&&e.xdestroywindow.window==st->tray_xwindow){
      st->tray_xwindow=0;st->tray_xsource=0;tray_xstop(st);tray_sni_setup(st);return G_SOURCE_REMOVE;
    }
  }
  return G_SOURCE_CONTINUE;
}

static gboolean tray_xmonitor(gpointer data){
  LauncherState *st=data;
  if(!st->tray_xdisplay||!st->tray_xembedded||
     XGetSelectionOwner(st->tray_xdisplay,st->tray_xselection)!=st->tray_xmanager){
    st->tray_xcheck=0;tray_xstop(st);
    write_daemon_line("tray-transport\tstatusnotifier");
    tray_sni_setup(st);return G_SOURCE_REMOVE;
  }
  return G_SOURCE_CONTINUE;
}

static gboolean tray_xsetup(LauncherState *st){
  Display *d=XOpenDisplay(NULL);
  if(!d)return FALSE;
  int screen=DefaultScreen(d);
  char name[64];g_snprintf(name,sizeof(name),"_NET_SYSTEM_TRAY_S%d",screen);
  Atom selection=XInternAtom(d,name,False);
  Window manager=XGetSelectionOwner(d,selection);
  if(!manager){XCloseDisplay(d);return FALSE;}
  Window root=RootWindow(d,screen);
  st->tray_xdisplay=d;st->tray_xselection=selection;st->tray_xmanager=manager;
  XErrorHandler prev=XSetErrorHandler(tray_xerror);
  Window icon=XCreateSimpleWindow(d,root,0,0,26,26,0,0,WhitePixel(d,screen));
  st->tray_xwindow=icon;
  XStoreName(d,icon,"AI Home Launch");
  XClassHint cls={.res_name="aih-launch-tray",.res_class="AIHLaunch"};
  XSetClassHint(d,icon,&cls);
  unsigned long pid=(unsigned long)getpid();
  XChangeProperty(d,icon,XInternAtom(d,"_NET_WM_PID",False),XA_CARDINAL,32,PropModeReplace,(unsigned char*)&pid,1);
  unsigned long info[]={0,1};Atom embed=XInternAtom(d,"_XEMBED_INFO",False);
  XChangeProperty(d,icon,embed,embed,32,PropModeReplace,(unsigned char*)info,2);
  XSelectInput(d,icon,ExposureMask|StructureNotifyMask|ButtonPressMask|ButtonReleaseMask);
  XEvent ev;memset(&ev,0,sizeof(ev));
  ev.xclient.type=ClientMessage;ev.xclient.window=manager;ev.xclient.message_type=XInternAtom(d,"_NET_SYSTEM_TRAY_OPCODE",False);ev.xclient.format=32;
  ev.xclient.data.l[0]=CurrentTime;ev.xclient.data.l[1]=0;ev.xclient.data.l[2]=icon;
  Status sent=XSendEvent(d,manager,False,NoEventMask,&ev);
  XSync(d,False);XSetErrorHandler(prev);
  if(!sent){tray_xstop(st);return FALSE;}
  // A dock request is not yet evidence of embedding. The monitor abandons
  // unresponsive owners and falls back to SNI without duplicating the icon.
  st->tray_xsource=g_unix_fd_add(ConnectionNumber(d),G_IO_IN|G_IO_ERR|G_IO_HUP,tray_xio,st);
  st->tray_xcheck=g_timeout_add(2000,tray_xmonitor,st);
  // XSync may already have queued ReparentNotify before the fd watch.
  tray_xio(ConnectionNumber(d),G_IO_IN,st);
  write_daemon_line("tray-transport\txembed");
  return TRUE;
}
#endif

static void tray_setup(LauncherState *st){
#if LAUNCHER_USE_X11
  if(tray_xsetup(st))return;
#endif
  write_daemon_line("tray-transport\tstatusnotifier");
  tray_sni_setup(st);
}
static void tray_cleanup(LauncherState *st){
  tray_hide(st);
#if LAUNCHER_USE_X11
  tray_xstop(st);
#endif
  if(st->tray_watch)g_bus_unwatch_name(st->tray_watch);
  if(st->tray_item_id)g_dbus_connection_unregister_object(st->tray_bus,st->tray_item_id);
  if(st->tray_menu_id)g_dbus_connection_unregister_object(st->tray_bus,st->tray_menu_id);
  if(st->tray_window){gtk_window_destroy(GTK_WINDOW(st->tray_window));st->tray_window=NULL;}
  if(st->tray_node)g_dbus_node_info_unref(st->tray_node);
  g_clear_object(&st->tray_bus);
}
