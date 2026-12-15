// Pure TypeScript ISO/IEC 18004 Byte-mode ECC-L QR Code matrix & SVG generator (Versions 1..10).
// Supports payloads up to ~270 UTF-8 bytes with zero external runtime dependencies.

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);

(() => {
	let x = 1;
	for (let i = 0; i < 255; i++) {
		GF_EXP[i] = x;
		GF_LOG[x] = i;
		x <<= 1;
		if (x & 0x100) x ^= 0x11d;
	}
	for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
})();

function gfMul(a: number, b: number): number {
	if (a === 0 || b === 0) return 0;
	return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGeneratorPoly(ecLen: number): Uint8Array {
	let poly = new Uint8Array([1]);
	for (let i = 0; i < ecLen; i++) {
		const next = new Uint8Array(poly.length + 1);
		const root = GF_EXP[i];
		for (let j = 0; j < poly.length; j++) {
			next[j] ^= poly[j];
			next[j + 1] ^= gfMul(poly[j], root);
		}
		poly = next;
	}
	return poly;
}

function rsComputeECC(data: Uint8Array, ecLen: number): Uint8Array {
	const gen = rsGeneratorPoly(ecLen);
	const res = new Uint8Array(ecLen);
	for (let i = 0; i < data.length; i++) {
		const factor = data[i] ^ res[0];
		res.copyWithin(0, 1);
		res[ecLen - 1] = 0;
		if (factor !== 0) {
			for (let j = 0; j < ecLen; j++) {
				res[j] ^= gfMul(gen[j + 1], factor);
			}
		}
	}
	return res;
}

// Version specs for ECC-L (single-block or uniform multi-block): [version, dataCodewords, ecPerBlock, blocks]
const QR_VERSIONS: Array<[number, number, number, number]> = [
	[1, 19, 7, 1],
	[2, 34, 10, 1],
	[3, 55, 15, 1],
	[4, 80, 20, 1],
	[5, 108, 26, 1],
	[6, 136, 18, 2],
	[7, 156, 20, 2],
	[8, 194, 24, 2],
	[9, 232, 30, 2],
	[10, 274, 18, 4],
];

const ALIGNMENT_CENTERS: Record<number, number[]> = {
	1: [],
	2: [6, 18],
	3: [6, 22],
	4: [6, 26],
	5: [6, 30],
	6: [6, 34],
	7: [6, 22, 38],
	8: [6, 24, 42],
	9: [6, 26, 46],
	10: [6, 28, 50],
};

function encodePayload(bytes: Uint8Array): {
	version: number;
	codewords: Uint8Array;
} {
	const bitOverhead = bytes.length >= 0 ? 12 : 0; // mode (4) + len (8 for v1..9, 16 for v10+)
	let spec = QR_VERSIONS[QR_VERSIONS.length - 1];
	for (const cand of QR_VERSIONS) {
		const lenBits = cand[0] >= 10 ? 16 : 8;
		const capBits = cand[1] * 8;
		if (4 + lenBits + bytes.length * 8 <= capBits) {
			spec = cand;
			break;
		}
	}
	const [ver, totalData, ecPerBlock, numBlocks] = spec;
	const maxBytes = ver >= 10 ? totalData - 3 : totalData - 2;
	const clipped = bytes.slice(0, Math.min(bytes.length, maxBytes));

	const bits: number[] = [];
	const pushBits = (val: number, len: number) => {
		for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1);
	};
	pushBits(0b0100, 4); // Byte mode
	pushBits(clipped.length, ver >= 10 ? 16 : 8);
	for (const b of clipped) pushBits(b, 8);
	const capBits = totalData * 8;
	for (let i = 0; i < 4 && bits.length < capBits; i++) bits.push(0);
	while (bits.length % 8 !== 0) bits.push(0);

	const data = new Uint8Array(totalData);
	for (let i = 0; i < bits.length; i++) {
		if (bits[i]) data[i >> 3] |= 1 << (7 - (i & 7));
	}
	let padByteIdx = bits.length >> 3;
	let padAlt = 0;
	while (padByteIdx < totalData) {
		data[padByteIdx++] = padAlt % 2 === 0 ? 0xec : 0x11;
		padAlt++;
	}
	void bitOverhead;

	// Split into blocks & interleave (handles uniform or floor/ceil block splits)
	const baseLen = Math.floor(totalData / numBlocks);
	const extraBlocks = totalData % numBlocks;
	const dataBlocks: Uint8Array[] = [];
	const ecBlocks: Uint8Array[] = [];
	let offset = 0;
	for (let b = 0; b < numBlocks; b++) {
		const blen = baseLen + (b >= numBlocks - extraBlocks ? 1 : 0);
		const slice = data.slice(offset, offset + blen);
		offset += blen;
		dataBlocks.push(slice);
		ecBlocks.push(rsComputeECC(slice, ecPerBlock));
	}

	const out: number[] = [];
	const maxBlockLen = baseLen + (extraBlocks > 0 ? 1 : 0);
	for (let i = 0; i < maxBlockLen; i++) {
		for (let b = 0; b < numBlocks; b++) {
			if (i < dataBlocks[b].length) out.push(dataBlocks[b][i]);
		}
	}
	for (let i = 0; i < ecPerBlock; i++) {
		for (let b = 0; b < numBlocks; b++) {
			out.push(ecBlocks[b][i]);
		}
	}
	return { version: ver, codewords: new Uint8Array(out) };
}

export function encodeQRMatrix(text: string): boolean[][] {
	const bytes = new TextEncoder().encode(text || "ciatto://pair");
	const { version, codewords } = encodePayload(bytes);
	const size = 17 + version * 4;
	const modules: number[][] = Array.from({ length: size }, () =>
		Array(size).fill(-1),
	);
	const reserved: boolean[][] = Array.from({ length: size }, () =>
		Array(size).fill(false),
	);

	const setModule = (r: number, c: number, dark: boolean, isFunc = false) => {
		if (r < 0 || c < 0 || r >= size || c >= size) return;
		modules[r][c] = dark ? 1 : 0;
		if (isFunc) reserved[r][c] = true;
	};

	const placeFinder = (row: number, col: number) => {
		for (let r = -1; r <= 7; r++) {
			for (let c = -1; c <= 7; c++) {
				const rr = row + r;
				const cc = col + c;
				if (rr < 0 || cc < 0 || rr >= size || cc >= size) continue;
				const inOuter = r === 0 || r === 6 || c === 0 || c === 6;
				const inInner = r >= 2 && r <= 4 && c >= 2 && c <= 4;
				const isSep = r === -1 || r === 7 || c === -1 || c === 7;
				setModule(rr, cc, !isSep && (inOuter || inInner), true);
			}
		}
	};

	placeFinder(0, 0);
	placeFinder(0, size - 7);
	placeFinder(size - 7, 0);

	// Timing patterns
	for (let i = 8; i < size - 8; i++) {
		setModule(6, i, i % 2 === 0, true);
		setModule(i, 6, i % 2 === 0, true);
	}

	// Alignment patterns
	const centers = ALIGNMENT_CENTERS[version] || [];
	for (const r0 of centers) {
		for (const c0 of centers) {
			if (reserved[r0]?.[c0]) continue;
			for (let r = -2; r <= 2; r++) {
				for (let c = -2; c <= 2; c++) {
					const dark =
						Math.abs(r) === 2 || Math.abs(c) === 2 || (r === 0 && c === 0);
					setModule(r0 + r, c0 + c, dark, true);
				}
			}
		}
	}

	// Reserve format & dark module
	for (let i = 0; i <= 8; i++) {
		if (i !== 6) {
			setModule(8, i, false, true);
			setModule(i, 8, false, true);
		}
		if (i < 8) {
			setModule(8, size - 1 - i, false, true);
			setModule(size - 1 - i, 8, false, true);
		}
	}
	setModule(size - 8, 8, true, true);
	if (version >= 7) {
		for (let i = 0; i < 6; i++) {
			for (let j = 0; j < 3; j++) {
				setModule(size - 11 + j, i, false, true);
				setModule(i, size - 11 + j, false, true);
			}
		}
	}

	// Place data bits (mask 0: (r + c) % 2 === 0)
	let bitIdx = 0;
	const totalBits = codewords.length * 8;
	for (let col = size - 1; col > 0; col -= 2) {
		if (col === 6) col--;
		const upward = ((size - 1 - col) >> 1) % 2 === 0;
		for (let rowOffset = 0; rowOffset < size; rowOffset++) {
			const r = upward ? size - 1 - rowOffset : rowOffset;
			for (let dx = 0; dx < 2; dx++) {
				const c = col - dx;
				if (reserved[r][c]) continue;
				let bit = false;
				if (bitIdx < totalBits) {
					bit = ((codewords[bitIdx >> 3] >>> (7 - (bitIdx & 7))) & 1) === 1;
					bitIdx++;
				}
				const masked = ((r + c) & 1) === 0 ? !bit : bit;
				modules[r][c] = masked ? 1 : 0;
			}
		}
	}

	// Write format info for ECC-L (01) + mask 0 (000) -> masked BCH code = 0x77c4 (15 bits MSB-first)
	const formatBits = 0b111011111000100;
	for (let i = 0; i < 15; i++) {
		const dark = ((formatBits >>> (14 - i)) & 1) === 1;
		if (i < 6) setModule(8, i, dark, true);
		else if (i === 6) setModule(8, 7, dark, true);
		else if (i === 7) setModule(8, 8, dark, true);
		else if (i === 8) setModule(7, 8, dark, true);
		else setModule(14 - i, 8, dark, true);

		if (i < 8) setModule(size - 1 - i, 8, dark, true);
		else setModule(8, size - 15 + i, dark, true);
	}

	return modules.map((row) => row.map((v) => v === 1));
}

export function qrMatrixToSvgPath(matrix: boolean[][]): string {
	const parts: string[] = [];
	for (let r = 0; r < matrix.length; r++) {
		for (let c = 0; c < matrix[r].length; c++) {
			if (matrix[r][c]) {
				parts.push(`M${c},${r}h1v1h-1z`);
			}
		}
	}
	return parts.join("");
}
