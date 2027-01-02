#ifndef FYNED2D_SHADER_SHIM_H
#define FYNED2D_SHADER_SHIM_H

#include "d2d_shim.h"

#ifdef __cplusplus
extern "C" {
#endif

typedef struct F2DShaderProgram F2DShaderProgram;

int32_t f2d_device_shader_status(F2DDevice *dev);
int32_t f2d_device_last_shader_error(F2DDevice *dev, int32_t *out_stage);

int32_t f2d_shader_compile_hlsl(
    F2DDevice *dev,
    const char *hlsl_src,
    uint32_t hlsl_len,
    const char *entry_point,
    const char *name,
    uint32_t input_count,
    F2DShaderProgram **out_prog,
    char *err_buf,
    uint32_t err_buf_len);

void f2d_shader_destroy(F2DShaderProgram *prog);

int32_t f2d_surface_draw_shader(
    F2DSurface *surf,
    F2DShaderProgram *prog,
    int32_t out_left,
    int32_t out_top,
    int32_t out_right,
    int32_t out_bottom,
    const uint8_t *cbuf,
    uint32_t cbuf_len,
    F2DBitmap *const *inputs,
    uint32_t input_count);

int32_t f2d_surface_draw_backdrop_blur(
    F2DSurface *surf,
    int32_t x,
    int32_t y,
    int32_t w,
    int32_t h,
    float std_dev_px,
    float corner_radius_px);

#ifdef __cplusplus
}
#endif

#endif /* FYNED2D_SHADER_SHIM_H */
