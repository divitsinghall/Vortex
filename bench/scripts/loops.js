// Small, simple loops, because those are the ones V8 unrolls
const size = 4096;
const numbers = new Int32Array(size);
for (let i = 0; i < size; i++) {
    numbers[i] = i % 7;
}

function sum() {
    let total = 0;
    for (let i = 0; i < size; i++) {
        total = (total + numbers[i]) | 0;
    }
    return total;
}

function countBits(value) {
    let bits = 0;
    for (let i = 0; i < 32; i++) {
        bits += (value >>> i) & 1;
    }
    return bits;
}

const rounds = 400000;
let result = 0;
for (let round = 0; round < rounds; round++) {
    result = (result + sum()) | 0;
    for (let i = 0; i < 128; i++) {
        result = (result + countBits(round + i)) | 0;
    }
}
return { result };
