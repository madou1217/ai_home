import sys

try:
    from rapidocr_onnxruntime import RapidOCR
except ImportError:
    sys.exit("请在本地 Python 环境安装 rapidocr-onnxruntime，或配置 LINGUA_RAPIDOCR_PYTHON")

engine = RapidOCR(intra_op_num_threads=2, inter_op_num_threads=1)
lines, _ = engine(sys.argv[1])
print("\n".join(line[1] for line in lines or []))
