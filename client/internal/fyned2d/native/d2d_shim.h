#ifndef F2D_SHIM_H
#define F2D_SHIM_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct F2DDevice F2DDevice;
typedef struct F2DSurface F2DSurface;
typedef struct F2DBitmap F2DBitmap;
typedef struct F2DFont F2DFont;
typedef struct F2DTextLayout F2DTextLayout;

/* Result codes */
enum {
    F2D_OK = 0,
    F2D_ERR_DEVICE_LOST = -100
};

/* Text antialias modes */
enum {
    F2D_TEXT_AA_DEFAULT = 0,
    F2D_TEXT_AA_CLEARTYPE = 1,
    F2D_TEXT_AA_GRAYSCALE = 2
};

/* Text horizontal alignment */
enum {
    F2D_TEXT_ALIGN_LEADING = 0,
    F2D_TEXT_ALIGN_CENTER = 1,
    F2D_TEXT_ALIGN_TRAILING = 2
};

/* Bitmap interpolation modes */
enum {
    F2D_INTERP_LINEAR = 0,
    F2D_INTERP_NEAREST = 1
};

typedef struct F2DColor {
    float r;
    float g;
    float b;
    float a;
} F2DColor;

typedef struct F2DTextMetrics {
    float width;
    float height;
    float baseline;
} F2DTextMetrics;

int32_t f2d_device_create(F2DDevice **out_dev, int32_t *out_is_warp);
void f2d_device_destroy(F2DDevice *dev);

int32_t f2d_surface_create(F2DDevice *dev, uintptr_t hwnd, uint32_t width, uint32_t height, float dpi, F2DSurface **out_surf);
void f2d_surface_destroy(F2DSurface *surf);
int32_t f2d_surface_resize(F2DSurface *surf, uint32_t width, uint32_t height, float dpi);

int32_t f2d_surface_begin_draw(F2DSurface *surf, F2DColor clear_color);
int32_t f2d_surface_end_draw_only(F2DSurface *surf);
int32_t f2d_surface_present(F2DSurface *surf, uint32_t sync_interval);
int32_t f2d_surface_end_draw(F2DSurface *surf, uint32_t sync_interval);
void f2d_surface_set_text_aa(F2DSurface *surf, int32_t mode);
void f2d_push_clip(F2DSurface *surf, float x, float y, float w, float h);
void f2d_pop_clip(F2DSurface *surf);

int32_t f2d_draw_rounded_rect(F2DSurface *surf, float x, float y, float w, float h, float rx, float ry, F2DColor fill, F2DColor stroke, float stroke_width);
int32_t f2d_draw_ellipse(F2DSurface *surf, float cx, float cy, float rx, float ry, F2DColor fill, F2DColor stroke, float stroke_width);
int32_t f2d_draw_line(F2DSurface *surf, float x1, float y1, float x2, float y2, F2DColor color, float stroke_width);
int32_t f2d_draw_linear_gradient(F2DSurface *surf, float x, float y, float w, float h, float start_x, float start_y, float end_x, float end_y, F2DColor start_color, F2DColor end_color);
int32_t f2d_draw_radial_gradient(F2DSurface *surf, float x, float y, float w, float h, float center_x, float center_y, float offset_x, float offset_y, float radius_x, float radius_y, F2DColor start_color, F2DColor end_color);

int32_t f2d_bitmap_create(F2DSurface *surf, uint32_t width, uint32_t height, const uint8_t *premul_bgra, uint32_t stride, F2DBitmap **out_bmp);
void f2d_bitmap_destroy(F2DBitmap *bmp);
int32_t f2d_draw_bitmap(F2DSurface *surf, F2DBitmap *bmp, float dst_x, float dst_y, float dst_w, float dst_h, float opacity, int32_t interp_mode, int32_t has_src, float src_x, float src_y, float src_w, float src_h);
int32_t f2d_draw_bitmap_rounded(F2DSurface *surf, F2DBitmap *bmp, float dst_x, float dst_y, float dst_w, float dst_h, float corner_radius, float opacity, int32_t interp_mode, int32_t has_src, float src_x, float src_y, float src_w, float src_h);

int32_t f2d_font_create_memory(F2DDevice *dev, const uint8_t *data, uint32_t data_len, F2DFont **out_font);
void f2d_font_destroy(F2DFont *font);

int32_t f2d_text_layout_create(F2DDevice *dev, const uint16_t *text, uint32_t text_len, const uint16_t *font_family, F2DFont *custom_font, float font_size, int32_t bold, int32_t italic, int32_t underline, int32_t strikethrough, float tab_stop, F2DTextLayout **out_layout, F2DTextMetrics *out_metrics);
void f2d_text_layout_destroy(F2DTextLayout *layout);
int32_t f2d_draw_text_layout(F2DSurface *surf, F2DTextLayout *layout, float x, float y, F2DColor color);

int32_t f2d_measure_text(F2DDevice *dev, const uint16_t *text, uint32_t text_len, const uint16_t *font_family, float font_size, int32_t bold, int32_t italic, float max_width, F2DTextMetrics *out_metrics);
int32_t f2d_draw_text(F2DSurface *surf, const uint16_t *text, uint32_t text_len, const uint16_t *font_family, float font_size, int32_t bold, int32_t italic, int32_t no_wrap, float x, float y, float max_width, float max_height, F2DColor color);
int32_t f2d_draw_text_aligned(F2DSurface *surf, const uint16_t *text, uint32_t text_len, const uint16_t *font_family, float font_size, int32_t bold, int32_t italic, int32_t no_wrap, int32_t align, float x, float y, float max_width, float max_height, F2DColor color);

int32_t f2d_surface_capture_bgra(F2DSurface *surf, uint8_t *dst_buf, uint32_t dst_len, uint32_t *out_width, uint32_t *out_height);
int32_t f2d_apply_mica_backdrop(uintptr_t hwnd, int32_t dark_mode, int32_t extend_client_frame);
int32_t f2d_apply_window_backdrop(uintptr_t hwnd, int32_t backdrop_type, int32_t dark_mode, int32_t extend_mode);
int32_t f2d_apply_window_colors(uintptr_t hwnd, int32_t has_caption, uint32_t caption_rgb, int32_t has_text, uint32_t text_rgb, int32_t has_border, uint32_t border_rgb);

#ifdef __cplusplus
}
#endif

#endif /* F2D_SHIM_H */
