#ifndef FYNED2D_TSF_SHIM_H
#define FYNED2D_TSF_SHIM_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct F2DTSFManager F2DTSFManager;
typedef struct F2DTSFDoc F2DTSFDoc;

int32_t f2d_tsf_manager_create(F2DTSFManager **out_mgr);
void f2d_tsf_manager_destroy(F2DTSFManager *mgr);

int32_t f2d_tsf_doc_create(F2DTSFManager *mgr, uintptr_t hwnd, uintptr_t go_handle, F2DTSFDoc **out_doc);
void f2d_tsf_doc_destroy(F2DTSFDoc *doc);

void f2d_tsf_doc_set_focus(F2DTSFDoc *doc, int32_t enabled);
void f2d_tsf_doc_sync_text(F2DTSFDoc *doc, const uint16_t *text, int32_t text_len, int32_t sel_start, int32_t sel_end);
void f2d_tsf_doc_notify_layout(F2DTSFDoc *doc);
void f2d_tsf_doc_terminate_composition(F2DTSFDoc *doc);
int32_t f2d_tsf_doc_is_composing(F2DTSFDoc *doc);

#ifdef __cplusplus
}
#endif

#endif /* FYNED2D_TSF_SHIM_H */
