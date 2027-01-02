#ifndef FYNED2D_OLE_DROP_SHIM_H
#define FYNED2D_OLE_DROP_SHIM_H

#include "d2d_shim.h"

#ifdef __cplusplus
extern "C" {
#endif

typedef struct F2DDropTarget F2DDropTarget;

int32_t f2d_oledrop_attach(uintptr_t hwnd, uintptr_t go_handle, F2DDropTarget **out_target);
void f2d_oledrop_detach(F2DDropTarget *target);

#ifdef __cplusplus
}
#endif

#endif /* FYNED2D_OLE_DROP_SHIM_H */
