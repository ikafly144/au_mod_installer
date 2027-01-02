//go:build windows

package fyned2d

// roundRectSDFHLSL renders a rounded rectangle (supporting 4 independent corner radii,
// stroke, DropShadow, BoxShadow, Spread, BlurRadius, and Offset) in Direct2D
// Y-down physical pixel SCENE_POSITION space, outputting premultiplied RGBA.
const roundRectSDFHLSL = `
cbuffer constants : register(b0)
{
    float4 cCenterSize;   // xy = center px, zw = half inner rect size px
    float4 cRadius;       // x = TR, y = BR, z = TL, w = BL (px)
    float4 cParams;       // x = strokeWidthHalf, y = edgeSoftness, z = shadowBlurRadius, w = shadowSpread
    float4 cFillColor;    // straight RGBA [0..1]
    float4 cStrokeColor;  // straight RGBA [0..1]
    float4 cShadowColor;  // straight RGBA [0..1]
    float4 cShadowParams; // xy = shadowOffset px, z = addShadow (0/1), w = shadowType (0=drop, 1=box)
};

float calc_distance(float2 p, float2 b, float4 r)
{
    // Direct2D SCENE_POSITION is Y-down: p.y < 0 is top, p.y > 0 is bottom.
    float2 rr = (p.x > 0.0) ? r.xy : r.zw;
    float rad = (p.y < 0.0) ? rr.x : rr.y;
    float2 d = abs(p) - b + rad;
    return min(max(d.x, d.y), 0.0) + length(max(d, 0.0)) - rad;
}

float calc_distance_all_quadrants(float2 p, float2 size, float4 r)
{
    float2 d = abs(p) - size;
    float dist = length(max(d, 0.0)) + min(max(d.x, d.y), 0.0);

    // Top-left (p.x < 0, p.y < 0)
    float2 p_tl = p - float2(r.z - size.x, r.z - size.y);
    if (p_tl.x < 0.0 && p_tl.y < 0.0) dist = max(dist, length(p_tl) - r.z);

    // Top-right (p.x > 0, p.y < 0)
    float2 p_tr = p - float2(size.x - r.x, r.x - size.y);
    if (p_tr.x > 0.0 && p_tr.y < 0.0) dist = max(dist, length(p_tr) - r.x);

    // Bottom-right (p.x > 0, p.y > 0)
    float2 p_br = p - float2(size.x - r.y, size.y - r.y);
    if (p_br.x > 0.0 && p_br.y > 0.0) dist = max(dist, length(p_br) - r.y);

    // Bottom-left (p.x < 0, p.y > 0)
    float2 p_bl = p - float2(r.w - size.x, size.y - r.w);
    if (p_bl.x < 0.0 && p_bl.y > 0.0) dist = max(dist, length(p_bl) - r.w);

    return dist;
}

float4 main(float4 pos : SV_POSITION, float4 posScene : SCENE_POSITION) : SV_TARGET
{
    float2 p = posScene.xy - cCenterSize.xy;
    float2 rectSizeHalf = cCenterSize.zw;
    float4 radius = cRadius;
    float strokeWidthHalf = cParams.x;
    float edgeSoftness = cParams.y;
    float shadowBlurRadius = cParams.z;
    float shadowSpread = cParams.w;

    float maxRadius = max(max(radius.x, radius.y), max(radius.z, radius.w));
    bool calcAll = (maxRadius - 0.9) > (min(rectSizeHalf.x, rectSizeHalf.y) + strokeWidthHalf);

    float distShape;
    float4 fgColor = cFillColor;
    float fgCoverage;

    if (calcAll)
    {
        distShape = calc_distance_all_quadrants(p, rectSizeHalf + strokeWidthHalf, radius);
        fgCoverage = 1.0 - smoothstep(-edgeSoftness, edgeSoftness, distShape);
        if (strokeWidthHalf > 0.0)
        {
            float cb = 1.0 - smoothstep(strokeWidthHalf * 2.0 - edgeSoftness, strokeWidthHalf * 2.0 + edgeSoftness, abs(distShape));
            fgColor = lerp(cFillColor, cStrokeColor, cb);
        }
    }
    else
    {
        float4 innerR = max(radius - strokeWidthHalf, 0.0);
        distShape = calc_distance(p, rectSizeHalf, innerR);
        fgCoverage = 1.0 - smoothstep(strokeWidthHalf - edgeSoftness, strokeWidthHalf + edgeSoftness, distShape);
        if (strokeWidthHalf > 0.0)
        {
            float cb = smoothstep(-strokeWidthHalf - edgeSoftness, -strokeWidthHalf + edgeSoftness, distShape);
            fgColor = lerp(cFillColor, cStrokeColor, cb);
        }
    }

    float fgA = fgColor.a * fgCoverage;
    float3 fgPremul = fgColor.rgb * fgA;

    float shA = 0.0;
    float3 shPremul = float3(0.0, 0.0, 0.0);

    if (cShadowParams.z > 0.5)
    {
        float2 origSize = rectSizeHalf + strokeWidthHalf;
        float2 shadowSize = origSize;
        float4 shadowRadius = radius;

        if (shadowSpread != 0.0)
        {
            shadowSize = max(origSize + shadowSpread, 0.0);
            float rx = (origSize.x > 0.0) ? (shadowSize.x / origSize.x) : 1.0;
            float ry = (origSize.y > 0.0) ? (shadowSize.y / origSize.y) : 1.0;
            shadowRadius = max(radius * min(rx, ry), 0.0);
        }

        float blurInset = shadowBlurRadius * 0.5;
        shadowSize = max(shadowSize - blurInset, 0.0);
        shadowRadius = max(shadowRadius - blurInset, 0.0);

        float2 sp = p - cShadowParams.xy;
        float distShadow;
        if (calcAll)
        {
            distShadow = calc_distance_all_quadrants(sp, shadowSize, shadowRadius);
        }
        else
        {
            distShadow = calc_distance(sp, shadowSize, shadowRadius);
        }

        shA = cShadowColor.a * (1.0 - smoothstep(-edgeSoftness, shadowBlurRadius + edgeSoftness, distShadow));

        if (cShadowParams.w < 0.5)
        {
            float outerDist = calcAll ? distShape : calc_distance(p, rectSizeHalf + strokeWidthHalf, radius);
            float mask = smoothstep(-2.0 * edgeSoftness, 0.0, outerDist);
            shA *= mask;
        }
        shPremul = cShadowColor.rgb * shA;
    }

    // Porter-Duff foreground over shadow in premultiplied alpha.
    float outA = fgA + shA * (1.0 - fgA);
    float3 outRGB = fgPremul + shPremul * (1.0 - fgA);
    return float4(outRGB, outA);
}
`

// ellipseSDFHLSL renders an ellipse with stroke and DropShadow/BoxShadow in Direct2D
// Y-down physical pixel SCENE_POSITION space, outputting premultiplied RGBA.
const ellipseSDFHLSL = `
cbuffer constants : register(b0)
{
    float4 cCenterRadii;  // xy = center px, zw = radii (rx, ry) px
    float4 cParams;       // x = strokeWidth, y = edgeSoftness, z = shadowBlurRadius, w = shadowSpread
    float4 cFillColor;    // straight RGBA [0..1]
    float4 cStrokeColor;  // straight RGBA [0..1]
    float4 cShadowColor;  // straight RGBA [0..1]
    float4 cShadowParams; // xy = shadowOffset px, z = addShadow (0/1), w = shadowType (0=drop, 1=box)
};

float calc_ellipse_dist(float2 p, float2 r)
{
    const float eps = 1e-3;
    r = max(r, eps);
    float2 f = p / r;
    return (dot(f, f) - 1.0) / max(length(2.0 * f / r), eps);
}

float4 main(float4 pos : SV_POSITION, float4 posScene : SCENE_POSITION) : SV_TARGET
{
    float2 p = posScene.xy - cCenterRadii.xy;
    float2 radii = cCenterRadii.zw;
    float strokeWidth = cParams.x;
    float edgeSoftness = cParams.y;
    float shadowBlurRadius = cParams.z;
    float shadowSpread = cParams.w;

    float dist = calc_ellipse_dist(p, radii);
    float4 fgColor = cFillColor;

    if (strokeWidth > 0.0)
    {
        float2 innerR = radii - strokeWidth;
        float fillMask = 0.0;
        if (innerR.x > 1.0 && innerR.y > 1.0)
        {
            float distInner = calc_ellipse_dist(p, innerR);
            fillMask = smoothstep(edgeSoftness, -edgeSoftness, distInner);
        }
        fgColor = lerp(cStrokeColor, cFillColor, fillMask);
    }

    float fgCoverage = smoothstep(edgeSoftness, -edgeSoftness, dist);
    float fgA = fgColor.a * fgCoverage;
    float3 fgPremul = fgColor.rgb * fgA;

    float shA = 0.0;
    float3 shPremul = float3(0.0, 0.0, 0.0);

    if (cShadowParams.z > 0.5)
    {
        float2 shadowR = radii;
        if (shadowSpread != 0.0)
        {
            shadowR = max(radii + shadowSpread, 0.0);
        }
        float blurInset = shadowBlurRadius * 0.5;
        shadowR = max(shadowR - blurInset, 0.0);

        float2 sp = p - cShadowParams.xy;
        float distShadow = calc_ellipse_dist(sp, shadowR);
        shA = cShadowColor.a * (1.0 - smoothstep(-edgeSoftness, shadowBlurRadius + edgeSoftness, distShadow));

        if (cShadowParams.w < 0.5)
        {
            float mask = smoothstep(-2.0 * edgeSoftness, 0.0, dist);
            shA *= mask;
        }
        shPremul = cShadowColor.rgb * shA;
    }

    float outA = fgA + shA * (1.0 - fgA);
    float3 outRGB = fgPremul + shPremul * (1.0 - fgA);
    return float4(outRGB, outA);
}
`
