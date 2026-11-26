"""Place raster page images over invisible text from LibreOffice and OCR."""

import sys
from pathlib import Path

import pikepdf as pdf
from PIL import Image


TEXT_SHOW = {"Tj", "TJ", "'", '"'}
TEXT_STATE = {
    "q", "Q", "cm", "BT", "ET", "Tf", "Tc", "TL", "Tw", "Tz", "Ts",
    "Td", "TD", "Tm", "T*", "BMC", "BDC", "EMC",
}
INVISIBLE = ([3], pdf.Operator("Tr"))


def copy_resources(resources):
    # Font objects and accessibility properties retain mappings needed for text.
    return pdf.Dictionary({
        key: resources[key] for key in ("/Font", "/Properties") if key in resources
    })


def keep_text(document, content, resources, forms):
    instructions = []
    kept_forms = pdf.Dictionary()
    source_forms = resources.get("/XObject", pdf.Dictionary())
    for operands, operator in pdf.parse_content_stream(content):
        name = str(operator)
        if name in TEXT_SHOW:
            instructions.extend((INVISIBLE, (operands, operator)))
        elif name in TEXT_STATE:
            instructions.append((operands, operator))
        elif name == "Do":
            key = str(operands[0])
            source = source_forms.get(key)
            if source is None or source.get("/Subtype") != pdf.Name.Form:
                continue
            objgen = source.objgen
            form_resources = source.get("/Resources", resources)
            cache_key = (objgen, resources.objgen) if "/Resources" not in source else (objgen,)
            if cache_key not in forms:
                # Register first so an invalid cyclic Form cannot recurse forever.
                forms[cache_key] = None
                form_text, form_kept = keep_text(document, source, form_resources, forms)
                if form_text:
                    form = document.make_stream(form_text)
                    form["/Type"] = pdf.Name.XObject
                    form["/Subtype"] = pdf.Name.Form
                    for attr in ("/BBox", "/Matrix"):
                        if attr in source:
                            form[attr] = source[attr]
                    form["/Resources"] = form_kept
                    forms[cache_key] = form
            form = forms[cache_key]
            if form is not None:
                kept_forms[key] = form
                instructions.append((operands, operator))

    target_resources = copy_resources(resources)
    target_resources["/XObject"] = kept_forms
    return pdf.unparse_content_stream(instructions), target_resources


def inherited_rotation(page):
    node = page.obj
    while node is not None:
        if "/Rotate" in node:
            return int(node.Rotate) % 360
        node = node.get("/Parent")
    return 0


def raster_matrix(page):
    # Poppler writes the MediaBox at its displayed rotation. Map that image
    # back to the page coordinates so existing text and destinations still align.
    left, bottom, right, top = page.mediabox
    width, height = right - left, top - bottom
    return {
        0: (width, 0, 0, height, left, bottom),
        90: (0, height, -width, 0, right, bottom),
        180: (-width, 0, 0, -height, right, top),
        270: (0, -height, width, 0, left, top),
    }[inherited_rotation(page)]


def raster_image(document, filename):
    with Image.open(filename) as image:
        colorspace = {"L": pdf.Name.DeviceGray, "RGB": pdf.Name.DeviceRGB}[image.mode]
        width, height = image.size
    stream = document.make_stream(Path(filename).read_bytes())
    stream["/Type"] = pdf.Name.XObject
    stream["/Subtype"] = pdf.Name.Image
    stream["/Filter"] = pdf.Name.DCTDecode
    stream["/ColorSpace"] = colorspace
    stream["/BitsPerComponent"] = 8
    stream["/Width"], stream["/Height"] = width, height
    return stream


def keep_links(page):
    if "/Annots" not in page.obj:
        return
    links = pdf.Array()
    for annotation in page.obj.Annots:
        if annotation.get("/Subtype") == pdf.Name.Link:
            if "/AP" in annotation:
                del annotation["/AP"]
            if "/BS" in annotation:
                del annotation["/BS"]
            annotation["/Border"] = pdf.Array([0, 0, 0])
            links.append(annotation)
    page.obj["/Annots"] = links


def discard_original_resources(page):
    for key in ("/AF", "/Metadata", "/PieceInfo", "/Thumb"):
        if key in page.obj:
            del page.obj[key]
    node = page.obj.get("/Parent")
    while node is not None:
        if "/Resources" in node:
            del node["/Resources"]
        node = node.get("/Parent")


def build(source, output, prefix):
    prefix = Path(prefix)
    images = sorted(prefix.parent.glob(prefix.name + "-*.jpg"))
    with pdf.Pdf.open(source) as document:
        if len(document.pages) != len(images):
            raise ValueError("PDF page count differs from raster page count")
        for page, filename in zip(document.pages, images, strict=True):
            content, resources = b"", pdf.Dictionary()
            if "/Contents" in page.obj:
                content, resources = keep_text(document, page, page.resources, {})
            page.obj["/Resources"] = resources
            raster = page.add_resource(raster_image(document, filename), pdf.Name.XObject, prefix="Raster")
            drawing = pdf.unparse_content_stream([
                ([], pdf.Operator("q")),
                (list(raster_matrix(page)), pdf.Operator("cm")),
                ([raster], pdf.Operator("Do")),
                ([], pdf.Operator("Q")),
            ])
            page.obj["/Contents"] = document.make_stream(b"q\n" + content + b"\nQ\n" + drawing)
            keep_links(page)
        for page in document.pages:
            discard_original_resources(page)
        # Outlines and named destinations keep the same page objects.
        for key in ("/AcroForm", "/AF", "/Metadata", "/PieceInfo"):
            if key in document.Root:
                del document.Root[key]
        names = document.Root.get("/Names")
        if names is not None and "/EmbeddedFiles" in names:
            del names["/EmbeddedFiles"]
        document.save(output, preserve_pdfa=False)


if __name__ == "__main__":
    build(*sys.argv[1:])
